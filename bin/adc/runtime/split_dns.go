package runtime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

// Forward the original packet, including EDNS and DNSSEC flags. A standard
// query has one uncompressed question; no earlier name can be referenced.
func dnsQuestion(packet []byte) (string, bool) {
	if len(packet) < 17 || packet[2]&0xf8 != 0 || binary.BigEndian.Uint16(packet[4:]) != 1 {
		return "", false
	}
	labels := []string{}
	for pos := 12; pos < len(packet) && pos < 12+255; {
		n := int(packet[pos])
		pos++
		if n == 0 {
			return strings.ToLower(strings.Join(labels, ".")), pos+4 <= len(packet)
		}
		if n > 63 || pos+n > len(packet) {
			return "", false
		}
		label := string(packet[pos : pos+n])
		if strings.Contains(label, ".") {
			return "", false
		}
		labels = append(labels, label)
		pos += n
	}
	return "", false
}

type dnsRoutes map[string][]string

func (routes dnsRoutes) lookup(name string) []string {
	for name != "" {
		if servers := routes[name]; len(servers) > 0 {
			return servers
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return routes[""]
}

func dnsFrame(r io.Reader) ([]byte, error) {
	var size uint16
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return nil, err
	}
	data := make([]byte, size)
	_, err := io.ReadFull(r, data)
	return data, err
}

func writeDNSFrame(w io.Writer, data []byte) error {
	frame := binary.BigEndian.AppendUint16(nil, uint16(len(data)))
	_, err := w.Write(append(frame, data...))
	return err
}

func exchangeDNS(ctx context.Context, network, addr string, query []byte) ([]byte, error) {
	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	if network == "tcp" {
		if err := writeDNSFrame(conn, query); err != nil {
			return nil, err
		}
		return dnsFrame(conn)
	}
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	data := make([]byte, 65535)
	n, err := conn.Read(data)
	return data[:n], err
}

func (routes dnsRoutes) answer(ctx context.Context, network string, query []byte) []byte {
	name, ok := dnsQuestion(query)
	if !ok {
		return nil
	}
	// Never retry a private name against the public resolver list.
	for _, server := range routes.lookup(name) {
		reply, err := exchangeDNS(ctx, network, server, query)
		if err == nil && len(reply) >= 12 && reply[2]&0x80 != 0 && reply[0] == query[0] && reply[1] == query[1] {
			code := reply[3] & 15
			if code != 2 && code != 5 {
				return reply
			}
		}
	}
	failure := append([]byte(nil), query...)
	failure[2] |= 0x80
	failure[3] = 0x82 // SERVFAIL, recursion available
	return failure
}

func startSplitDNS(ctx context.Context, raw string) error {
	if raw == "" {
		return nil
	}
	var cfg shared.SplitDNS
	if json.Unmarshal([]byte(raw), &cfg) != nil || len(cfg[""]) == 0 {
		return errors.New("некорректная конфигурация split DNS")
	}
	routes := dnsRoutes{}
	for zone, servers := range cfg {
		for _, server := range servers {
			ip, err := netip.ParseAddr(server)
			if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
				return errors.New("некорректный адрес DNS")
			}
			routes[zone] = append(routes[zone], net.JoinHostPort(server, "53"))
		}
	}
	_, err := routes.listen(ctx, "127.0.0.1:53")
	return err
}

func (routes dnsRoutes) listen(ctx context.Context, addr string) (string, error) {
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		return "", fmt.Errorf("split DNS TCP: %w", err)
	}
	udp, err := net.ListenPacket("udp4", tcp.Addr().String())
	if err != nil {
		tcp.Close()
		return "", fmt.Errorf("split DNS UDP: %w", err)
	}
	context.AfterFunc(ctx, func() { tcp.Close(); udp.Close() })
	slots := make(chan struct{}, 128)
	go func() {
		buf := make([]byte, 65535)
		for {
			n, peer, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
			default:
				continue
			}
			go func(packet []byte) {
				defer func() { <-slots }()
				if reply := routes.answer(ctx, "udp", packet); reply != nil {
					udp.WriteTo(reply, peer)
				}
			}(append([]byte(nil), buf[:n]...))
		}
	}()
	go func() {
		for {
			conn, err := tcp.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
			default:
				conn.Close()
				continue
			}
			go func() {
				defer func() { <-slots }()
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				for {
					query, err := dnsFrame(conn)
					if err != nil {
						return
					}
					reply := routes.answer(ctx, "tcp", query)
					if reply == nil || writeDNSFrame(conn, reply) != nil {
						return
					}
				}
			}()
		}
	}()
	return tcp.Addr().String(), nil
}
