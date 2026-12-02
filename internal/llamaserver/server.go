package llamaserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/inference"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/viper"
)

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	MaxTokens   int           `json:"max_tokens"`
	Temperature float64       `json:"temperature"`
	Stream      bool          `json:"stream"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Timings struct {
		PromptN     int     `json:"prompt_n"`
		PromptMS    float64 `json:"prompt_ms"`
		PredictedN  int     `json:"predicted_n"`
		PredictedMS float64 `json:"predicted_ms"`
	} `json:"timings"`
}

type GenerateStats struct {
	Content          string
	PromptTokens     int
	CompletionTokens int
	PromptTokPerSec  float64
	GenTokPerSec     float64
	TTFT             float64
}

func Host() string {
	return viper.GetString("llama_server.host")
}

func Port() int {
	host := Host()
	parts := strings.Split(host, ":")
	if len(parts) >= 3 {
		var p int
		fmt.Sscanf(parts[len(parts)-1], "%d", &p)
		if p > 0 {
			return p
		}
	}
	return 8090
}

func Bin() string {
	return config.ExpandHome(viper.GetString("llama_server.bin"))
}

func BinForProfile(profileName string) string {
	return ResolveBinary(viper.GetString(fmt.Sprintf("profiles.%s.bin", profileName)), viper.GetString("llama_server.bin"))
}

func ResolveBinary(profileBin, defaultBin string) string {
	if profileBin != "" {
		return config.ExpandHome(profileBin)
	}
	return config.ExpandHome(defaultBin)
}

func AllBinPaths() []string {
	seen := map[string]bool{}
	var paths []string

	global := Bin()
	seen[global] = true
	paths = append(paths, global)

	profiles := viper.GetStringMap("profiles")
	for name := range profiles {
		if b := viper.GetString(fmt.Sprintf("profiles.%s.bin", name)); b != "" {
			expanded := config.ExpandHome(b)
			if !seen[expanded] {
				seen[expanded] = true
				paths = append(paths, expanded)
			}
		}
	}
	return paths
}

func VLLMImage() string {
	if img := viper.GetString("vllm.image"); img != "" {
		return img
	}
	return "docker.io/vllm/vllm-openai-rocm:latest"
}

func VLLMContainerPrefix() string {
	if p := viper.GetString("vllm.container_prefix"); p != "" {
		return p
	}
	return "auriga-vllm"
}

// VLLMContainerName is the podman container name used by the vllm-serve adapter.
func VLLMContainerName(port int) string {
	return fmt.Sprintf("%s-%d", VLLMContainerPrefix(), port)
}

// IsVLLMAdapter reports whether bin is the podman adapter (legacy container
// backend) instead of a native vLLM console script.
func IsVLLMAdapter(bin string) bool {
	return strings.HasSuffix(filepath.Base(bin), "vllm-serve")
}

// StopVLLMOnPort stops a vLLM instance on port, whether it runs inside the
// podman adapter or as a native process. Returns true when something matched.
func StopVLLMOnPort(port int) bool {
	ctx := context.Background()
	stopped := false

	if _, err := exec.RunCapture(ctx, "podman", []string{"stop", VLLMContainerName(port)}, exec.RunOpts{}); err == nil {
		stopped = true
	}

	pattern := fmt.Sprintf(`vllm serve .*--port %d(\s|$)`, port)
	if _, err := exec.RunCapture(ctx, "pkill", []string{"-f", pattern}, exec.RunOpts{}); err == nil {
		stopped = true
	}
	return stopped
}

func GGUFDir() string {
	return config.ExpandHome(viper.GetString("llama_server.gguf_dir"))
}

func MMProjDir() string {
	return config.ExpandHome(viper.GetString("llama_server.mmproj_dir"))
}

func ConfiguredModels() []string {
	return viper.GetStringSlice("llama_server.models")
}

func FindLocalGGUF(hfRepo string) string {
	repoName := filepath.Base(hfRepo)
	repoName = strings.TrimSuffix(repoName, "-GGUF")
	dir := GGUFDir()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".gguf") {
			if strings.Contains(strings.ToLower(e.Name()), strings.ToLower(repoName)) {
				return filepath.Join(dir, e.Name())
			}
		}
	}
	return ""
}

func Slot1Port() int {
	return config.SlotPort(1)
}

func Slot2Port() int {
	return config.SlotPort(2)
}

func SlotPort(slot int) int {
	if slot == 2 {
		return Slot2Port()
	}
	return Slot1Port()
}

func AllSlotPorts() []int {
	return []int{Slot1Port(), Slot2Port()}
}

// ModelTypeFromName guesses dense/moe from a GGUF filename. Upstream MoE names
// carry an "-A<n>B" marker (gemma-4-26B-A4B, Qwen3.6-35B-A3B).
func ModelTypeFromName(modelName string) string {
	if idx := strings.Index(modelName, "-A"); idx >= 0 {
		for i := idx + 2; i < len(modelName); i++ {
			if modelName[i] >= '0' && modelName[i] <= '9' {
				continue
			}
			if modelName[i] == 'B' {
				return "moe"
			}
			break
		}
	}
	return "dense"
}

// SpecLabel maps a llama.cpp --spec-type value to the short label the CLI shows.
func SpecLabel(specType string) string {
	switch specType {
	case "":
		return ""
	case "draft-mtp":
		return "mtp"
	case "draft-dspark":
		return "dspark"
	}
	return strings.TrimPrefix(specType, "draft-")
}

// ProfilePort is the port a profile runs on: an explicit profiles.<name>.port
// wins, otherwise it is derived from its type (moe -> slot 2, everything else
// -> slot 1), falling back to the model filename when the type is unset.
func ProfilePort(name string) int {
	if strata.IsProfile(name) {
		return strata.ProfilePort(name)
	}
	profileKey := fmt.Sprintf("profiles.%s", name)
	if p := viper.GetInt(profileKey + ".port"); p > 0 {
		return p
	}
	pType := viper.GetString(profileKey + ".type")
	if pType == "" {
		pType = ModelTypeFromName(viper.GetString(profileKey + ".model"))
	}
	if pType == "moe" {
		return Slot2Port()
	}
	return Slot1Port()
}

// ProfileAlias returns the --alias value a profile passes to llama-server, if any.
func ProfileAlias(name string) string {
	flags := viper.GetStringSlice(fmt.Sprintf("profiles.%s.flags", name))
	for i, f := range flags {
		if f == "--alias" && i+1 < len(flags) {
			return flags[i+1]
		}
	}
	return ""
}

// ProfileForPort maps a listening port back to the profile that serves it. The
// active-profile marker written by serve/switch wins; then the served model id
// is matched against model, model_dir, --alias and the profile name (a server
// started with --alias reports the alias, not the filename).
func ProfileForPort(port int) string {
	if e, err := inference.ForPort(port); err == nil && e.Backend == "strata" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		model, err := e.RunningModel(ctx)
		if err == nil {
			if name := strata.ActiveProfile(port); name != "" && strata.Active(port) && model == e.Model {
				return name
			}
			for name := range viper.GetStringMap("profiles") {
				if !strata.IsProfile(name) || ProfilePort(name) != port {
					continue
				}
				if candidate, err := inference.ForProfile(name, port); err == nil && candidate.Model == model {
					return name
				}
			}
		}
		return fmt.Sprintf("port-%d", port)
	}
	if active := ReadActiveProfile(port); active != "" {
		return active
	}

	runningModel := ""
	client := &http.Client{Timeout: 2 * time.Second}
	if resp, err := client.Get(fmt.Sprintf("http://localhost:%d/v1/models", port)); err == nil {
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		var result struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &result) == nil && len(result.Data) > 0 {
			runningModel = filepath.Base(result.Data[0].ID)
		}
	}

	profiles := viper.GetStringMap("profiles")

	if runningModel != "" {
		for name := range profiles {
			if ProfilePort(name) != port {
				continue
			}
			profileKey := fmt.Sprintf("profiles.%s", name)
			if filepath.Base(viper.GetString(profileKey+".model")) == runningModel {
				return name
			}
			if filepath.Base(viper.GetString(profileKey+".model_dir")) == runningModel {
				return name
			}
		}
		for name := range profiles {
			if ProfilePort(name) != port {
				continue
			}
			if ProfileAlias(name) == runningModel || name == runningModel {
				return name
			}
		}
	}

	for name := range profiles {
		if ProfilePort(name) == port {
			return name
		}
	}
	return fmt.Sprintf("port-%d", port)
}

func profileFileForPort(port int) string {
	return fmt.Sprintf("/tmp/auriga-llama-server-%d.profile", port)
}

func WriteActiveProfile(port int, profile string) {
	os.WriteFile(profileFileForPort(port), []byte(profile), 0644)
}

func ReadActiveProfile(port int) string {
	data, err := os.ReadFile(profileFileForPort(port))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func RemoveActiveProfile(port int) {
	os.Remove(profileFileForPort(port))
}

func HostForPort(port int) string {
	host := Host()
	parts := strings.Split(host, ":")
	if len(parts) >= 3 {
		parts[len(parts)-1] = fmt.Sprintf("%d", port)
		return strings.Join(parts, ":")
	}
	return fmt.Sprintf("http://localhost:%d", port)
}

func IsOllamaRunning(ctx context.Context) bool {
	out, err := exec.RunCapture(ctx, "pgrep", []string{"-f", "ollama serve"}, exec.RunOpts{})
	return err == nil && strings.TrimSpace(out) != ""
}

func Start(ctx context.Context, modelPath string, mmprojPath string, extraFlags []string) (*os.Process, error) {
	return StartWithCtx(ctx, "llama-server", Bin(), modelPath, mmprojPath, extraFlags, 65536, Port())
}

// StartWithCtx starts an inference server. The backend parameter ("llama-server" or "vllm")
// controls how modelPath is passed and which context-size flag is injected.
// All other flags (flash-attn, gpu-layers, metrics, etc.) come from extraFlags.
func StartWithCtx(ctx context.Context, backend string, bin string, modelPath string, mmprojPath string, extraFlags []string, ctxSize int, port int) (*os.Process, error) {
	if backend != "llama-server" && backend != "vllm" {
		return nil, fmt.Errorf("unsupported direct backend %q; use profile serve/switch", backend)
	}
	if _, err := os.Stat(bin); err != nil {
		return nil, fmt.Errorf("binary not found: %s", bin)
	}

	if IsOllamaRunning(ctx) {
		ui.Warn("Ollama is running — both will compete for GPU resources")
	}

	if port <= 0 {
		port = Port()
	}

	var args []string
	label := "llama-server"

	if backend == "vllm" {
		label = "vLLM"
		if ctxSize <= 0 {
			ctxSize = 8192
		}
		args = []string{
			"serve", modelPath,
			"--host", "0.0.0.0",
			"--port", fmt.Sprintf("%d", port),
			"--max-model-len", fmt.Sprintf("%d", ctxSize),
		}
	} else {
		if ctxSize <= 0 {
			ctxSize = 65536
		}
		args = []string{
			"-m", modelPath,
			"--host", "0.0.0.0",
			"--port", fmt.Sprintf("%d", port),
			"--ctx-size", fmt.Sprintf("%d", ctxSize),
		}
		if mmprojPath != "" {
			args = append(args, "--mmproj", mmprojPath)
		}
	}
	args = append(args, extraFlags...)

	ui.Info(fmt.Sprintf("Starting %s with %s", label, filepath.Base(modelPath)))
	ui.Logger.Debug("cmd", "bin", bin, "args", strings.Join(args, " "))

	logPath := fmt.Sprintf("/tmp/%s-auriga-%s.log", backend, time.Now().Format("2006-01-02_1504"))
	logFile, _ := os.Create(logPath)

	env := os.Environ()
	if backend == "vllm" && IsVLLMAdapter(bin) {
		env = append(env,
			"VLLM_IMAGE="+VLLMImage(),
			"VLLM_CONTAINER_PREFIX="+VLLMContainerPrefix(),
		)
	}

	attr := &os.ProcAttr{
		Dir:   "/tmp",
		Env:   env,
		Files: []*os.File{os.Stdin, logFile, logFile},
	}

	proc, err := os.StartProcess(bin, append([]string{bin}, args...), attr)
	if err != nil {
		logFile.Close()
		return nil, fmt.Errorf("failed to start %s: %w", label, err)
	}

	healthTimeout := time.Duration(viper.GetInt("llama_server.health_timeout")) * time.Second
	if healthTimeout <= 0 {
		healthTimeout = 120 * time.Second
	}
	if err := WaitForHealthOnPort(port, healthTimeout); err != nil {
		logFile.Close()
		proc.Kill()
		return nil, err
	}

	ui.Ok(fmt.Sprintf("%s ready on port %d (PID %d)", label, port, proc.Pid))
	ui.Info(fmt.Sprintf("Log: %s", logPath))
	return proc, nil
}

func Stop(proc *os.Process) {
	if proc != nil {
		ui.Info("Stopping llama-server...")
		proc.Kill()
		proc.Wait()
	}
	time.Sleep(2 * time.Second)
}

func WaitForHealth(timeout time.Duration) error {
	return WaitForHealthOnPort(Port(), timeout)
}

func WaitForHealthOnPort(port int, timeout time.Duration) error {
	url := fmt.Sprintf("%s/health", HostForPort(port))
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("llama-server health check timeout after %s", timeout)
}

func Generate(prompt string, maxTokens int, temperature float64, timeout time.Duration) (string, error) {
	if temperature == 0 {
		temperature = 0.3
	}

	payload := chatRequest{
		Model: "local",
		Messages: []chatMessage{
			{Role: "user", Content: prompt},
		},
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Stream:      false,
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	client := &http.Client{Timeout: timeout}
	resp, err := client.Post(Host()+"/v1/chat/completions", "application/json", strings.NewReader(string(data)))
	if err != nil {
		return "", fmt.Errorf("llama-server call failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("llama-server returned %d", resp.StatusCode)
	}

	var chatResp chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("invalid response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return "", fmt.Errorf("empty response from llama-server")
	}
	return chatResp.Choices[0].Message.Content, nil
}

func GenerateWithStats(prompt string, maxTokens int, temperature float64, timeout time.Duration) (GenerateStats, error) {
	return GenerateAt(inference.Endpoint{URL: Host(), Model: "local", Backend: "llama-server"}, prompt, maxTokens, temperature, timeout)
}

func GenerateAt(endpoint inference.Endpoint, prompt string, maxTokens int, temperature float64, timeout time.Duration) (GenerateStats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	resp, err := endpoint.Request(ctx, http.MethodPost, "/v1/chat/completions", endpoint.ChatPayload(prompt, maxTokens, temperature, false))
	if err != nil {
		return GenerateStats{}, fmt.Errorf("llama-server call failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return GenerateStats{}, fmt.Errorf("llama-server returned %d", resp.StatusCode)
	}

	var chatResp chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return GenerateStats{}, fmt.Errorf("invalid response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return GenerateStats{}, fmt.Errorf("empty response from llama-server")
	}

	stats := GenerateStats{
		Content:          chatResp.Choices[0].Message.Content,
		PromptTokens:     chatResp.Usage.PromptTokens,
		CompletionTokens: chatResp.Usage.CompletionTokens,
	}

	if chatResp.Timings.PromptMS > 0 && chatResp.Timings.PromptN > 0 {
		stats.PromptTokPerSec = float64(chatResp.Timings.PromptN) / (chatResp.Timings.PromptMS / 1000.0)
		stats.TTFT = chatResp.Timings.PromptMS
	}
	if chatResp.Timings.PredictedMS > 0 && chatResp.Timings.PredictedN > 0 {
		stats.GenTokPerSec = float64(chatResp.Timings.PredictedN) / (chatResp.Timings.PredictedMS / 1000.0)
	}

	return stats, nil
}
