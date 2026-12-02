package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
)

func TestRootCmd_Help(t *testing.T) {
	cmd := NewRootCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"--help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("root --help failed: %v", err)
	}

	output := buf.String()
	for _, want := range []string{
		"auriga profile serve qwen3.6-vision --slot 1",
		"auriga profile stop                           # Stop llama-server instances",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("When root help is shown, it should contain %q", want)
		}
	}
	if strings.Contains(output, "restart Ollama") {
		t.Error("When root help is shown, it should not claim profile stop restarts Ollama")
	}
}

func TestVersionCmd(t *testing.T) {
	cmd := NewRootCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("version failed: %v", err)
	}
}

func TestRootCmd_SubcommandRegistration(t *testing.T) {
	cmd := NewRootCmd()
	expected := []string{"version", "profile", "model", "benchmark", "ps", "show", "sweep"}

	cmds := make(map[string]bool)
	for _, c := range cmd.Commands() {
		cmds[c.Name()] = true
	}

	for _, name := range expected {
		if !cmds[name] {
			t.Errorf("expected subcommand %q not found", name)
		}
	}
}

func TestRootCmd_ObsoleteCommandsAreNotRegistered(t *testing.T) {
	cmd := NewRootCmd()
	for _, name := range []string{"fix", "serve"} {
		t.Run("When obsolete command "+name+" is requested, it should be unavailable", func(t *testing.T) {
			for _, candidate := range cmd.Commands() {
				if candidate.Name() == name {
					t.Fatalf("obsolete command %q is registered", name)
				}
			}
		})
	}
}

func TestProfileLifecycleCommands_RequireSlot(t *testing.T) {
	root := NewRootCmd()
	for _, name := range []string{"serve", "switch"} {
		t.Run("When profile "+name+" has no slot, it should reject execution", func(t *testing.T) {
			cmd, _, err := root.Find([]string{"profile", name})
			if err != nil {
				t.Fatal(err)
			}
			if cmd.Flags().Lookup("slot") == nil {
				t.Fatalf("profile %s should define slot flag", name)
			}
			if err := cmd.RunE(cmd, []string{"test"}); err == nil || !strings.Contains(err.Error(), "slot") {
				t.Fatalf("expected required slot error, got %v", err)
			}
		})
	}
}

func TestConfiguredProfileViews(t *testing.T) {
	tests := []struct {
		name string
		args []string
		rows []string
	}{
		{
			name: "When listing profiles, it should show one schema with effective ports and executables",
			args: []string{"profile", "list"},
			rows: []string{
				"PROFILE BACKEND TYPE PORT SPEC REPO MODEL VISION BIN",
				"broken llama-server dense - - - broken.gguf no /env/llama-server",
				"dense llama-server dense 18990 mtp - Dense.gguf yes /env/llama-server",
				"moe llama-server moe 18991 - - Model-A3B.gguf no /env/llama-server",
				"pinned vllm moe 18994 - - weights - /opt/vllm-serve",
				"strata strata moe 18991 - - pack - -",
				"vllm-moe vllm moe 18991 - - weights - /opt/vllm",
			},
		},
		{
			name: "When showing config, it should agree with profile list on configured metadata",
			args: []string{"show", "config"},
			rows: []string{
				"PROFILE TYPE PORT MODEL VISION FLAGS BIN",
				"broken dense - broken.gguf no - /env/llama-server",
				"dense dense 18990 Dense.gguf yes --spec-type=draft-mtp /env/llama-server",
				"moe moe 18991 Model-A3B.gguf no - /env/llama-server",
				"pinned moe 18994 weights - --api-key=[redacted] /opt/vllm-serve",
				"strata moe 18991 pack - - -",
				"vllm-moe moe 18991 weights - - /opt/vllm",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("LLAMA_SERVER_BIN", "/env/llama-server")
			t.Setenv("PATH", t.TempDir())
			path := filepath.Join(t.TempDir(), "config.yaml")
			g.Expect(os.WriteFile(path, []byte(`
llama_server:
  slot_1_port: 18990
  slot_2_port: 18991
  bin: /opt/llama-server
vllm:
  bin: /opt/vllm
profiles:
  vllm-moe: {backend: vllm, type: moe, model_dir: /models/weights}
  strata: {backend: strata, type: moe, model_dir: /models/pack}
  pinned:
    backend: vllm
    type: moe
    model_dir: /models/weights
    port: 18994
    bin: /opt/vllm-serve
    flags: [--api-key=fixture-secret]
  moe: {model: Model-A3B.gguf}
  dense: {model: Dense.gguf, mmproj: vision.gguf, flags: [--spec-type=draft-mtp]}
  broken: {model: broken.gguf, port: invalid}
`), 0600)).To(Succeed())

			var stdout, stderr bytes.Buffer
			cmd := NewRootCmd()
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(append([]string{"--config", path}, tt.args...))
			g.Expect(cmd.Execute()).To(Succeed())

			var rows []string
			for line := range strings.SplitSeq(stdout.String(), "\n") {
				fields := strings.Fields(line)
				if len(fields) == 0 {
					continue
				}
				switch fields[0] {
				case "PROFILE", "broken", "dense", "moe", "pinned", "strata", "vllm-moe":
					rows = append(rows, strings.Join(fields, " "))
				}
			}
			g.Expect(rows).To(Equal(tt.rows))
			g.Expect(stderr.String()).To(ContainSubstring(`profile "broken": port must be an integer`))
			g.Expect(stderr.String()).To(ContainSubstring(`profile "strata": unable to read Strata runtime metadata`))
			g.Expect(stdout.String() + stderr.String()).NotTo(ContainSubstring("fixture-secret"))
		})
	}
}

func TestProfileListConfigErrors(t *testing.T) {
	tests := []struct {
		name      string
		malformed bool
	}{
		{name: "When the explicitly selected config is invalid, it should fail before listing profiles", malformed: true},
		{name: "When the explicitly selected config is missing, it should fail before listing profiles"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if tt.malformed {
				g.Expect(os.WriteFile(path, []byte("profiles: ["), 0600)).To(Succeed())
			}
			var out bytes.Buffer
			cmd := NewRootCmd()
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"--config", path, "profile", "list"})
			g.Expect(cmd.Execute()).To(MatchError(ContainSubstring("load Auriga configuration")))
			g.Expect(out.String()).To(BeEmpty())
		})
	}
}

func TestPinnedProfileRejectsOtherSlot(t *testing.T) {
	for _, operation := range []string{"serve", "switch"} {
		t.Run("When a pinned profile conflicts with the "+operation+" slot, it should reject before checking assets", func(t *testing.T) {
			g := NewWithT(t)
			viper.Reset()
			t.Cleanup(viper.Reset)
			path := filepath.Join(t.TempDir(), "config.yaml")
			g.Expect(os.WriteFile(path, []byte(`profiles:
  pinned: {model: missing.gguf, port: 8090}
`), 0600)).To(Succeed())
			cmd := NewRootCmd()
			cmd.SetArgs([]string{"--config", path, "--yes", "profile", operation, "pinned", "--slot", "2"})
			g.Expect(cmd.Execute()).To(MatchError(ContainSubstring("pinned to port 8090, incompatible with slot 2")))
		})
	}
}
