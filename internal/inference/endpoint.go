// Package inference resolves the HTTP identity used by all inference clients.
package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/strata"
	"github.com/spf13/viper"
)

type Endpoint struct {
	URL, Model, Backend string
	HealthPath          string
	RequiredLoRA        string
	key                 string
}

// ForRuntime keeps rollback identity and credentials tied to the saved launch.
func ForRuntime(r strata.Runtime) Endpoint {
	key, _ := r.Config["api_key"].(string)
	return Endpoint{URL: "http://" + net.JoinHostPort(r.Host, strconv.Itoa(r.Port)),
		Model: r.Model(), Backend: "strata", key: key}
}

func ForProfile(name string, port int) (Endpoint, error) {
	return forProfile(name, port, true)
}

// ForConfiguredProfile resolves the desired endpoint without selecting saved runtime state.
func ForConfiguredProfile(name string, port int) (Endpoint, error) {
	return forProfile(name, port, false)
}

func forProfile(name string, port int, useSaved bool) (Endpoint, error) {
	p := "profiles." + name + "."
	e := Endpoint{Backend: viper.GetString(p + "backend")}
	if e.Backend == "" {
		e.Backend = "llama-server"
	}
	if port == 0 {
		port = viper.GetInt(p + "port")
		if e.Backend == "strata" {
			port = strata.ProfilePort(name)
		}
	}
	if port < 1 || port > 65535 {
		return e, fmt.Errorf("invalid inference port %d", port)
	}
	if useSaved && e.Backend == "strata" && strata.ActiveProfile(port) == name && strata.Active(port) {
		r, err := strata.Previous(name, port)
		if err != nil {
			return e, err
		}
		return ForRuntime(r), nil
	}
	host := viper.GetString("llama_server.host")
	if host == "" {
		host = "http://localhost:8090"
	}
	u, err := url.Parse(host)
	if err != nil || u.Hostname() == "" {
		return e, fmt.Errorf("invalid inference host")
	}
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	e.URL = strings.TrimRight(u.String(), "/")
	if e.Backend == "strata" {
		data, err := os.ReadFile(config.ExpandHome(viper.GetString(p + "runtime_config")))
		if err != nil {
			return e, fmt.Errorf("strata runtime_config: %w", err)
		}
		var runtime struct {
			Host  string `json:"host"`
			Model string `json:"model_name"`
		}
		if err := json.Unmarshal(data, &runtime); err != nil {
			return e, err
		}
		if h := viper.GetString(p + "host"); h != "" {
			runtime.Host = h
		}
		if runtime.Host == "" || runtime.Model == "" {
			return e, fmt.Errorf("strata requires host and model_name")
		}
		e.URL = "http://" + net.JoinHostPort(runtime.Host, strconv.Itoa(port))
		e.Model = runtime.Model
		key, err := os.ReadFile(config.ExpandHome(viper.GetString(p + "api_key_file")))
		if err != nil || strings.TrimSpace(string(key)) == "" {
			return e, fmt.Errorf("cannot read Strata api_key_file")
		}
		info, err := os.Stat(config.ExpandHome(viper.GetString(p + "api_key_file")))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			return e, fmt.Errorf("strata api_key_file must not be group/world accessible")
		}
		e.key = strings.TrimSpace(string(key))
	}
	return e, nil
}

func ForPort(port int) (Endpoint, error) {
	if name := strata.ActiveProfile(port); name != "" && strata.Active(port) {
		r, err := strata.Previous(name, port)
		if err != nil {
			return Endpoint{}, err
		}
		return ForRuntime(r), nil
	}
	var lastErr error
	names := make([]string, 0)
	for name := range viper.GetStringMap("profiles") {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p := "profiles." + name + "."
		if viper.GetString(p+"backend") == "strata" && strata.ProfilePort(name) == port {
			e, err := ForProfile(name, port)
			if err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				model, probeErr := e.RunningModel(ctx)
				cancel()
				if probeErr == nil && model == e.Model {
					return e, nil
				}
				if probeErr != nil {
					lastErr = probeErr
				} else {
					lastErr = fmt.Errorf("strata served identity does not match profile %q", name)
				}
				continue
			}
			lastErr = err
		}
	}
	if lastErr != nil {
		// Different backends can occupy the same slot. A configured Strata
		// candidate must not hide a currently running llama-server or vLLM.
		plain, err := ForProfile("", port)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, probeErr := plain.RunningModel(ctx)
			cancel()
			if probeErr == nil {
				return plain, nil
			}
		}
		return Endpoint{}, lastErr
	}
	return ForProfile("", port)
}

func (e Endpoint) Request(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.URL+path, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if e.key != "" {
		req.Header.Set("Authorization", "Bearer "+e.key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&failure) == nil && failure.Error.Message != "" {
			message := failure.Error.Message
			if e.key != "" {
				message = strings.ReplaceAll(message, e.key, "[redacted]")
			}
			return nil, fmt.Errorf("inference %s returned HTTP %d: %q", path, resp.StatusCode, message)
		}
		return nil, fmt.Errorf("inference %s returned HTTP %d", path, resp.StatusCode)
	}
	return resp, nil
}

func (e Endpoint) RunningModel(ctx context.Context) (string, error) {
	resp, err := e.Request(ctx, "GET", "/v1/models", nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if len(result.Data) != 1 || result.Data[0].ID == "" {
		return "", fmt.Errorf("expected exactly one served model")
	}
	if e.Backend == "strata" && result.Data[0].Status.Value != "loaded" {
		return "", fmt.Errorf("strata API model is not loaded")
	}
	return result.Data[0].ID, nil
}

func (e Endpoint) Ready(ctx context.Context) error {
	path := "/health"
	if e.Backend == "podman" {
		if e.HealthPath != "" {
			resp, err := e.Request(ctx, "GET", e.HealthPath, nil)
			if err != nil {
				return err
			}
			_ = resp.Body.Close()
		}
		model, err := e.RunningModel(ctx)
		if err != nil {
			return err
		}
		if model != e.Model {
			return fmt.Errorf("served model does not match the Podman profile")
		}
		return nil
	}
	resp, err := e.Request(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if e.Backend == "strata" {
		var state struct {
			Loaded bool   `json:"loaded"`
			Model  string `json:"model"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
			return err
		}
		if !state.Loaded {
			return fmt.Errorf("strata model is not loaded")
		}
		if state.Model != e.Model {
			return fmt.Errorf("strata serves %q, expected %q", state.Model, e.Model)
		}
		model, err := e.RunningModel(ctx)
		if err != nil {
			return err
		}
		if model != e.Model {
			return fmt.Errorf("strata API model identity mismatch")
		}
	}
	return nil
}

// CheckLoadedLoRA verifies the configured adapter after the model is ready.
func (e Endpoint) CheckLoadedLoRA(ctx context.Context) error {
	if e.RequiredLoRA == "" {
		return nil
	}
	adapters, err := e.LoadedLoRAs(ctx)
	if err != nil {
		return err
	}
	for _, adapter := range adapters {
		if filepath.Clean(adapter.Path) == e.RequiredLoRA {
			return nil
		}
	}
	return fmt.Errorf("expected LoRA adapter %q is not loaded", filepath.Base(e.RequiredLoRA))
}

type LoRAAdapter struct {
	ID    *int     `json:"id"`
	Path  string   `json:"path"`
	Scale *float64 `json:"scale"`
}

// LoadedLoRAs reports the server's loaded adapters and their default scales.
func (e Endpoint) LoadedLoRAs(ctx context.Context) ([]LoRAAdapter, error) {
	resp, err := e.Request(ctx, http.MethodGet, "/lora-adapters", nil)
	if err != nil {
		return nil, fmt.Errorf("check loaded LoRA adapters: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var adapters []LoRAAdapter
	if err := json.NewDecoder(resp.Body).Decode(&adapters); err != nil {
		return nil, fmt.Errorf("decode loaded LoRA adapters: %w", err)
	}
	if adapters == nil {
		return nil, fmt.Errorf("expected a list of loaded LoRA adapters")
	}
	for _, adapter := range adapters {
		if adapter.Path == "" {
			return nil, fmt.Errorf("server did not report the path of a loaded LoRA adapter")
		}
	}
	return adapters, nil
}

func (e Endpoint) Wait(ctx context.Context) error {
	var last error
	for {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		last = e.Ready(probe)
		cancel()
		if last == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", ctx.Err(), last)
		case <-time.After(time.Second):
		}
	}
}

func (e Endpoint) ChatPayload(prompt string, maxTokens int, temperature float64, thinking bool) map[string]any {
	payload := map[string]any{"model": e.Model, "messages": []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens": maxTokens, "temperature": temperature, "stream": false}
	if e.Backend == "strata" {
		effort := "none"
		if thinking {
			effort = "high"
		}
		payload["reasoning_effort"] = effort
	} else if !thinking {
		payload["chat_template_kwargs"] = map[string]bool{"enable_thinking": false}
	}
	return payload
}
