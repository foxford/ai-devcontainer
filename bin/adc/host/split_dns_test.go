package host

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

func TestResolvedDNSRoutes(t *testing.T) {
	servers := `Global:
Link 2 (wifi): 10.1.0.9
Link 3 (vpn0): 100.100.100.100 fd7a:115c:a1e0::53
Link 4 (docker0):
Link 38 (other): 198.18.0.2
Link 39 (dev): 10.0.0.7 10.0.0.8`
	domains := `Global:
Link 39 (dev): ~dev.example.org
Link 38 (other): ~.
Link 3 (vpn0): node.consul ~consul ~EXAMPLE.org ~example.org
Link 2 (wifi):
Link 4 (docker0):`
	resolv := "nameserver 10.1.0.9\nnameserver 198.18.0.2\nsearch node.consul\n"
	args := resolvedDNSArgs(servers, domains, resolv)
	if len(args) != 4 || strings.Join(args[:3], " ") != "--dns 127.0.0.1 -e" {
		t.Fatal(args)
	}
	var got shared.SplitDNS
	if err := json.Unmarshal([]byte(strings.TrimPrefix(args[3], "ADC_SPLIT_DNS=")), &got); err != nil {
		t.Fatal(err)
	}
	want := shared.SplitDNS{"": {"10.1.0.9", "198.18.0.2"}, "example.org": {"100.100.100.100"}, "consul": {"100.100.100.100"}, "node.consul": {"100.100.100.100"}, "dev.example.org": {"10.0.0.7", "10.0.0.8"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if !reflect.DeepEqual(args, resolvedDNSArgs(servers, strings.Replace(domains, "~EXAMPLE.org ~example.org", "~example.org", 1), resolv)) {
		t.Fatal("equivalent routes changed container key")
	}
}

func TestNoSplitDNSKeepsDockerDefaults(t *testing.T) {
	for _, tc := range [][3]string{
		{"", "", ""},
		{"Link 1 (eth): 10.0.0.1", "Link 1 (eth): ~.", "nameserver 10.0.0.1"},
		{"Link 1 (vpn): 127.0.0.53", "Link 1 (vpn): ~corp.test", "nameserver 10.0.0.1"},
		{"Link 1 (vpn): 10.0.0.7", "Link 1 (vpn): ~corp.test", "nameserver 127.0.0.53"},
		{"Link 1 (vpn): 10.0.0.7", "Link 2 (other): ~corp.test", "nameserver 10.0.0.1"},
	} {
		if args := resolvedDNSArgs(tc[0], tc[1], tc[2]); len(args) != 0 {
			t.Fatal(args)
		}
	}
	t.Setenv("ADC_SPLIT_DNS", "0")
	if args := splitDNSArgs(); len(args) != 0 {
		t.Fatal(args)
	}
}

func TestSplitDNSLocalDockerOnly(t *testing.T) {
	read := func(name string, args ...string) string {
		switch name + " " + strings.Join(args, " ") {
		case "resolvectl dns":
			return "Link 7 (vpn): 10.77.0.2"
		case "resolvectl domain":
			return "Link 7 (vpn): ~corp.test"
		case "docker context inspect --format {{.Endpoints.docker.Host}}":
			return "unix:///var/run/docker.sock"
		}
		t.Fatal(name, args)
		return ""
	}
	const resolv = "nameserver 10.0.0.1"
	for _, tc := range []struct {
		host, context string
		want          bool
	}{
		{"", "", true},
		{"tcp://remote:2376", "", false},
		{"ssh://remote", "", false},
		{"unix:///var/run/docker.sock", "", true},
		{"ssh://remote", "local", true},
	} {
		if got := len(detectSplitDNS(resolv, tc.host, tc.context, read)) > 0; got != tc.want {
			t.Fatal(tc)
		}
	}
	if args := resolvedDNSArgs("Link 2 (eth): 10.0.0.1", "Link 2 (eth): home.arpa", resolv); len(args) != 0 {
		t.Fatal("ordinary search domain enabled split DNS")
	}
}
