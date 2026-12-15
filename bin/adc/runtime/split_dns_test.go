package runtime

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func testDNSQuery(name string) []byte {
	q := []byte{0x42, 1, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(name, ".") {
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	return append(q, 0, 0, 1, 0, 1)
}

func TestSplitDNSLookup(t *testing.T) {
	routes := dnsRoutes{"": {"normal"}, "example.org": {"vpn"}, "dev.example.org": {"dev"}}
	for host, want := range map[string]string{"Example.Org": "vpn", "www.example.org": "vpn", "app.DEV.example.org": "dev", "badexample.org": "normal", "example.org.test": "normal"} {
		name, ok := dnsQuestion(testDNSQuery(host))
		if !ok || routes.lookup(name)[0] != want {
			t.Fatal(host, name)
		}
	}
	for _, q := range [][]byte{nil, make([]byte, 17), testDNSQuery("test")[:17], testDNSQuery(strings.Repeat("x", 64)), testDNSQuery(strings.Repeat("abc.", 65) + "test")} {
		if _, ok := dnsQuestion(q); ok {
			t.Fatal("accepted invalid DNS question")
		}
	}
}

func TestSplitDNSForwarding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, network := range []string{"udp", "tcp"} {
		t.Run(network, func(t *testing.T) {
			var addr string
			reply := func(q []byte) []byte { q[2] |= 128; return q }
			done := make(chan error, 1)
			if network == "udp" {
				server, err := net.ListenPacket("udp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				addr = server.LocalAddr().String()
				go func() {
					buf := make([]byte, 512)
					n, peer, err := server.ReadFrom(buf)
					if err == nil {
						_, err = server.WriteTo(reply(buf[:n]), peer)
					}
					done <- err
				}()
			} else {
				server, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				addr = server.Addr().String()
				go func() {
					c, err := server.Accept()
					if err == nil {
						defer c.Close()
						var query []byte
						query, err = dnsFrame(c)
						if err == nil {
							err = writeDNSFrame(c, reply(query))
						}
					}
					done <- err
				}()
			}
			routes := dnsRoutes{"": {"invalid"}, "corp.test": {addr}}
			local, err := routes.listen(ctx, "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			q := testDNSQuery("project.corp.test")
			got, err := exchangeDNS(ctx, network, local, q)
			if err != nil || string(got) != string(reply(q)) {
				t.Fatal(got, err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSplitDNSFailureStaysPrivate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := startSplitDNS(ctx, ""); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{}`, `{"":["127.0.0.1"]}`, `{"":["bad"]}`} {
		if err := startSplitDNS(ctx, raw); err == nil {
			t.Fatal(raw)
		}
	}
	public, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer public.Close()
	routes := dnsRoutes{"": {public.LocalAddr().String()}, "corp.test": {"invalid"}}
	resp := routes.answer(ctx, "udp", testDNSQuery("app.corp.test"))
	if resp[3]&15 != 2 {
		t.Fatal("expected SERVFAIL")
	}
	public.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, _, err := public.ReadFrom(make([]byte, 512)); err == nil {
		t.Fatal("private query leaked to public DNS")
	}
}
