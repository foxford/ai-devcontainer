package host

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

// Docker flattens systemd-resolved's per-link routes. Only opt in for a
// local Linux Engine and a confirmed split-DNS configuration.
func splitDNSArgs() []string {
	if runtime.GOOS != "linux" || os.Getenv("ADC_SPLIT_DNS") == "0" {
		return nil
	}
	data, err := os.ReadFile("/run/systemd/resolve/resolv.conf")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return detectSplitDNS(string(data), os.Getenv("DOCKER_HOST"), os.Getenv("DOCKER_CONTEXT"), func(name string, args ...string) string {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=cat")
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	})
}

func detectSplitDNS(resolv, endpoint, dockerContext string, read func(string, ...string) string) []string {
	servers := read("resolvectl", "dns")
	if servers == "" {
		return nil
	}
	args := resolvedDNSArgs(servers, read("resolvectl", "domain"), resolv)
	if len(args) == 0 {
		return nil
	}
	if dockerContext != "" || endpoint == "" {
		endpoint = read("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	}
	if endpoint != "unix:///var/run/docker.sock" && endpoint != "unix:///run/docker.sock" {
		return nil
	}
	return args
}

// Join the two resolvectl reports by link, never by line number.
func resolvedDNSArgs(servers, domains, resolv string) []string {
	links := map[string][]string{}
	add := func(list []string, raw string) []string {
		ip, err := netip.ParseAddr(raw)
		if err == nil && ip.Is4() && ip.IsGlobalUnicast() && !slices.Contains(list, ip.String()) {
			return append(list, ip.String())
		}
		return list
	}
	for _, line := range strings.Split(servers, "\n") {
		link, values, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.HasPrefix(link, "Link ") {
			continue
		}
		for _, value := range strings.Fields(values) {
			links[link] = add(links[link], value)
		}
	}
	cfg := shared.SplitDNS{}
	for _, line := range strings.Split(domains, "\n") {
		link, values, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || len(links[link]) == 0 {
			continue
		}
		for _, domain := range strings.Fields(values) {
			suffix := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(domain), "~"), ".")
			if suffix == "" || len(suffix) > 253 || strings.ContainsAny(suffix, ":/") {
				continue
			}
			for _, ip := range links[link] {
				cfg[suffix] = add(cfg[suffix], ip)
			}
		}
	}
	if len(cfg) == 0 {
		return nil
	}
	for _, line := range strings.Split(resolv, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			cfg[""] = add(cfg[""], fields[1])
		}
	}
	if len(cfg[""]) == 0 {
		return nil
	}
	// A single interface with only the usual DHCP search domains needs no proxy.
	distinct := false
	for suffix, ips := range cfg {
		if suffix != "" && !slices.Equal(ips, cfg[""]) {
			distinct = true
			break
		}
	}
	if !distinct {
		return nil
	}
	data, _ := json.Marshal(cfg)
	return []string{"--dns", "127.0.0.1", "-e", "ADC_SPLIT_DNS=" + string(data)}
}
