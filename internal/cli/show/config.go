package show

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/jparrill/auriga-cli/internal/config"
	"github.com/jparrill/auriga-cli/internal/exec"
	"github.com/jparrill/auriga-cli/internal/llamaserver"
	"github.com/jparrill/auriga-cli/internal/podman"
	"github.com/jparrill/auriga-cli/internal/profilecatalog"
	"github.com/jparrill/auriga-cli/internal/ui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newShowConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Show connection URLs for all services",
		Long: `Display connection details for Ollama and llama-server instances,
including LAN, Tailscale, and localhost URLs. Useful for configuring
OpenCode or other clients.

Examples:
  auriga show config`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runShowConfig(cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

type endpoint struct {
	Service string
	Type    string
	Port    string
	Local   string
	LAN     string
	TS      string
}

func runShowConfig(out, warnings io.Writer) error {
	lanIP := detectLANIP()
	tsIP := detectTailscaleIP()

	var endpoints []endpoint

	ollamaPort := extractPort(viper.GetString("ollama.host"), "11434")
	endpoints = append(endpoints, endpoint{
		Service: "ollama",
		Type:    "-",
		Port:    ollamaPort,
		Local:   fmt.Sprintf("http://localhost:%s", ollamaPort),
		LAN:     formatURL(lanIP, ollamaPort),
		TS:      formatURL(tsIP, ollamaPort),
	})

	slotPorts := []int{config.SlotPort(1), config.SlotPort(2)}
	seenPorts := map[int]bool{}
	for i, sp := range slotPorts {
		ps := fmt.Sprintf("%d", sp)
		seenPorts[sp] = true
		endpoints = append(endpoints, endpoint{
			Service: "inference",
			Type:    fmt.Sprintf("slot-%d", i+1),
			Port:    ps,
			Local:   fmt.Sprintf("http://localhost:%s", ps),
			LAN:     formatURL(lanIP, ps),
			TS:      formatURL(tsIP, ps),
		})
	}

	slot1Port := fmt.Sprintf("%d", slotPorts[0])
	slot2Port := fmt.Sprintf("%d", slotPorts[1])

	profiles := profilecatalog.List(viper.GetViper())
	for _, profile := range profiles {
		for _, diagnostic := range profile.Diagnostics {
			_, _ = fmt.Fprintf(warnings, "  %s %v\n", ui.WarningStyle.Render("⚠"), diagnostic)
		}
		if profile.Podman != nil {
			port := ui.FormatPort(profile.Port)
			row := endpoint{Service: "podman (" + profile.Name + ")", Type: profile.Type, Port: port,
				Local: "-", LAN: "-", TS: "-"}
			switch profile.BindHost {
			case podman.BindHost:
				row.Local, row.LAN, row.TS = formatURL(podman.ProbeHost, port), formatURL(lanIP, port), formatURL(tsIP, port)
			case podman.ProbeHost:
				row.Local = formatURL(podman.ProbeHost, port)
			default:
				row.Service += " @ " + profile.BindHost
				if profile.BindHost == lanIP {
					row.LAN = formatURL(lanIP, port)
				}
				if profile.BindHost == tsIP {
					row.TS = formatURL(tsIP, port)
				}
			}
			endpoints = append(endpoints, row)
			continue
		}
		if profile.Port <= 0 || seenPorts[profile.Port] {
			continue
		}
		seenPorts[profile.Port] = true
		port := ui.FormatPort(profile.Port)
		row := endpoint{Service: fmt.Sprintf("%s (%s)", profile.Backend, profile.Name), Type: "custom", Port: port,
			Local: "http://localhost:" + port, LAN: formatURL(lanIP, port), TS: formatURL(tsIP, port)}
		if profile.RequiresAuth {
			row.Service += " (authenticated)"
			row.Local, row.LAN, row.TS = "-", "-", "-"
			if profile.BindHost != "" {
				row.TS = "http://" + net.JoinHostPort(profile.BindHost, port) + "/v1"
			}
		}
		endpoints = append(endpoints, row)
	}

	tbl := ui.NewTable("Connection URLs", "SERVICE", "TYPE", "PORT", "LOCALHOST", "LAN", "TAILSCALE")
	for _, e := range endpoints {
		tbl.AddRow(e.Service, e.Type, e.Port, e.Local, e.LAN, e.TS)
	}
	var output bytes.Buffer
	_ = tbl.PrintTo(&output)
	output.WriteByte('\n')
	printProfileDetails(&output, profiles)
	output.WriteByte('\n')
	printAPIEndpoints(&output, slot1Port, slot2Port, lanIP, tsIP)
	output.WriteByte('\n')
	printClientExamples(&output, slot1Port, slot2Port, lanIP, tsIP)
	_, err := output.WriteTo(out)
	return err
}

func printProfileDetails(out *bytes.Buffer, profiles []profilecatalog.Profile) {
	if len(profiles) == 0 {
		return
	}

	tbl := ui.NewTable("Profile Configuration", "PROFILE", "TYPE", "PORT", "MODEL", "VISION", "FLAGS", "BIN")
	for _, profile := range profiles {
		tbl.AddRow(profile.Name, ui.ValueOrDash(profile.Type), ui.FormatPort(profile.Port),
			ui.ValueOrDash(profile.Model), ui.FormatVision(profile.Vision), summarizeFlags(profile.Flags),
			ui.ValueOrDash(profile.Binary))
	}
	_ = tbl.PrintTo(out)
	for _, profile := range profiles {
		if profile.Podman == nil {
			continue
		}
		spec, err := profile.Podman.Resolve(viper.ConfigFileUsed(), profile.Port)
		if err != nil {
			fmt.Fprintf(out, "  %s: %v\n", profile.Name, err)
			continue
		}
		for _, member := range spec.Members {
			fmt.Fprintf(out, "  %s: %s:%d → %d/tcp, pull=%s, %s=%s\n",
				profile.Name, spec.Address, profile.Port, spec.ContainerPort, spec.Policy, member.Name, member.Image)
		}
	}
}

func summarizeFlags(flags []string) string {
	var parts []string
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "--api-key", "--hf-token":
			parts = append(parts, flags[i], "[redacted]")
			if i+1 < len(flags) && !strings.HasPrefix(flags[i+1], "--") {
				i++
			}
		case "--cache-type-k":
			if i+1 < len(flags) {
				parts = append(parts, "kv:"+flags[i+1])
				i++
			}
		case "--cache-type-v":
			i++ // skip value, already shown via cache-type-k
		case "--batch-size":
			if i+1 < len(flags) {
				parts = append(parts, "batch:"+flags[i+1])
				i++
			}
		case "--ubatch-size":
			i++ // skip, implied by batch
		case "--threads":
			if i+1 < len(flags) {
				parts = append(parts, "threads:"+flags[i+1])
				i++
			}
		case "--jinja":
			parts = append(parts, "jinja")
		case "--ctx-size":
			if i+1 < len(flags) {
				parts = append(parts, "ctx:"+flags[i+1])
				i++
			}
		default:
			if key, _, hasValue := strings.Cut(flags[i], "="); hasValue && (key == "--api-key" || key == "--hf-token") {
				parts = append(parts, key+"=[redacted]")
			} else {
				parts = append(parts, flags[i])
			}
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}

func detectModelTypeShow(modelName string) string {
	return llamaserver.ModelTypeFromName(modelName)
}

func printAPIEndpoints(out *bytes.Buffer, slot1Port, slot2Port, lanIP, tsIP string) {
	host := bestRemoteIP(lanIP, tsIP)

	tbl := ui.NewTable("OpenAI-Compatible API", "SERVICE", "ENDPOINT")
	tbl.AddRow("Ollama", fmt.Sprintf("http://%s:11434/v1", host))
	tbl.AddRow("Inference (slot-1)", fmt.Sprintf("http://%s:%s/v1", host, slot1Port))
	if slot1Port != slot2Port {
		tbl.AddRow("Inference (slot-2)", fmt.Sprintf("http://%s:%s/v1", host, slot2Port))
	}
	_ = tbl.PrintTo(out)
}

func printClientExamples(out *bytes.Buffer, slot1Port, slot2Port, lanIP, tsIP string) {
	host := bestRemoteIP(lanIP, tsIP)

	fmt.Fprintf(out, "  %s OpenCode / other clients:\n", ui.InfoStyle.Render("→"))
	fmt.Fprintln(out, "  # Ollama (OpenAI-compatible)")
	fmt.Fprintf(out, "  OPENAI_API_BASE=http://%s:11434/v1 OPENAI_API_KEY=unused\n", host)
	fmt.Fprintln(out, "  # Inference slot-1 (use the running backend's host and credentials)")
	fmt.Fprintf(out, "  OPENAI_API_BASE=http://%s:%s/v1\n", host, slot1Port)
	if slot1Port != slot2Port {
		fmt.Fprintln(out, "  # Inference slot-2 (use the running backend's host and credentials)")
		fmt.Fprintf(out, "  OPENAI_API_BASE=http://%s:%s/v1\n", host, slot2Port)
	}
}

func detectLANIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "-"
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() && ipNet.IP.To4() != nil {
			ip := ipNet.IP.String()
			if strings.HasPrefix(ip, "192.168.") || strings.HasPrefix(ip, "10.") || strings.HasPrefix(ip, "172.") {
				return ip
			}
		}
	}
	return "-"
}

func detectTailscaleIP() string {
	ctx := context.Background()
	out, err := exec.RunCapture(ctx, "tailscale", []string{"ip", "-4"}, exec.RunOpts{})
	if err != nil {
		return "-"
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Warning") {
			continue
		}
		if net.ParseIP(line) != nil {
			return line
		}
	}
	return "-"
}

func extractPort(hostURL, fallback string) string {
	parts := strings.Split(hostURL, ":")
	if len(parts) >= 3 {
		port := strings.TrimRight(parts[len(parts)-1], "/")
		if port != "" {
			return port
		}
	}
	return fallback
}

func formatURL(ip, port string) string {
	if ip == "-" {
		return "-"
	}
	return fmt.Sprintf("http://%s:%s", ip, port)
}

func bestRemoteIP(lanIP, tsIP string) string {
	if tsIP != "-" {
		return tsIP
	}
	if lanIP != "-" {
		return lanIP
	}
	return "localhost"
}
