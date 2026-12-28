package ports

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func TestProbe(t *testing.T) {
	sh := func(script string) {
		out, err := exec.Command("sh", "-c", script).CombinedOutput()
		t.Logf("$ %s (err %v)\n%s", script, err, out)
	}
	sh(`uname -a; sysctl net.ipv4.ip_local_port_range net.inet.ip.portrange net.inet.tcp.msl 2>/dev/null; grep -E '[[:space:]]23[0-9]{3}/' /etc/services; true`)

	all := ways(t)
	show := func(held string, port int) {
		var allowed, refused []string
		for _, w := range all {
			fd, _, err := w.bind(port)
			switch err {
			case nil:
				_ = syscall.Close(fd)
				allowed = append(allowed, w.String())
			case syscall.EADDRINUSE:
				refused = append(refused, w.String())
			default:
				refused = append(refused, fmt.Sprintf("%s (%v)", w, err))
			}
		}
		t.Logf("HELD %s\n   allowed: %s\n   refused: %s", held, strings.Join(allowed, ", "), strings.Join(refused, ", "))
	}

	for _, holder := range all {
		for _, listening := range []bool{false, true} {
			if listening && holder.kind == syscall.SOCK_DGRAM {
				continue
			}
			fd, port, err := holder.bind(0)
			if err != nil {
				t.Fatal(err)
			}
			name := holder.String()
			if listening {
				name += ", listening"
				if err := syscall.Listen(fd, 5); err != nil {
					t.Fatal(err)
				}
			}
			show(name, port)
			_ = syscall.Close(fd)
		}
	}

	for _, network := range []string{"tcp4", "tcp6"} {
		address := map[string]string{"tcp4": "127.0.0.1:0", "tcp6": "[::1]:0"}[network]
		listener, err := net.Listen(network, address)
		if err != nil {
			t.Log(err)

			continue
		}
		port := portOf(t, listener.Addr())
		client, err := net.Dial(network, listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		server, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		show(network+" outgoing connection", portOf(t, client.LocalAddr()))
		_ = listener.Close()
		show(network+" accepted connection, listener closed", port)
		_ = server.Close()
		_, _ = client.Read(make([]byte, 1))
		_ = client.Close()
		sh(fmt.Sprintf(`netstat -an 2>/dev/null | grep '[.:]%d ' ; true`, port))
		show(network+" after the server closed first and then the client", port)
	}

	t.Error("PROBE: fails on purpose, so that the log is shown")
}
