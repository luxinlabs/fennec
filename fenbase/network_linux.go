package fenbase

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

func networkBroker(control int, allowed []string) {
	defer unix.Close(control)
	for {
		buffer := make([]byte, 4096)
		count, _, err := unix.Recvfrom(control, buffer, 0)
		if err != nil || count == 0 {
			return
		}
		destination := string(buffer[:count])
		permitted := false
		for _, value := range allowed {
			if destination == value {
				permitted = true
				break
			}
		}
		if !permitted {
			unix.Sendmsg(control, []byte("destination denied"), nil, nil, 0)
			continue
		}
		connection, err := net.DialTimeout("tcp", destination, 10*time.Second)
		if err != nil {
			unix.Sendmsg(control, []byte("destination unavailable"), nil, nil, 0)
			continue
		}
		file, err := connection.(*net.TCPConn).File()
		connection.Close()
		if err != nil {
			unix.Sendmsg(control, []byte("socket unavailable"), nil, nil, 0)
			continue
		}
		unix.Sendmsg(control, []byte("ok"), unix.UnixRights(int(file.Fd())), nil, 0)
		file.Close()
	}
}

func startNetworkProxy(profile *sandboxProfile) error {
	interfaceRequest, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	interfaceRequest.SetUint16(unix.IFF_UP | unix.IFF_LOOPBACK | unix.IFF_RUNNING)
	err = unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, interfaceRequest)
	unix.Close(fd)
	if err != nil {
		return err
	}
	// The proxy forwards each allowed model host on its real port (443 for
	// HTTPS providers) on a loopback address of this private namespace, and it
	// starts after the sandbox dropped its capabilities. The namespace has no
	// other interface, so no privileged port is worth protecting here. A
	// kernel that refuses the write still serves destinations on high ports.
	os.WriteFile("/proc/sys/net/ipv4/ip_unprivileged_port_start", []byte("0"), 0)
	return nil
}

// launchNetworkProxy starts the sandbox's proxy process. Its listeners are
// opened here and handed to it, so the agent starts without waiting for the
// proxy process to come up (FEN-1395): a connection made before then waits
// in the listener's queue. A proxy that fails to start leaves the agent
// without any network, as before.
func launchNetworkProxy(profile *sandboxProfile, diagnostics *os.File) error {
	control := os.NewFile(4, "network-broker")
	defer control.Close()
	files := []*os.File{control}
	defer func() {
		for _, file := range files[1:] {
			file.Close()
		}
	}()
	hand := func(address string) (string, error) {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return "", err
		}
		defer listener.Close()
		file, err := listener.(*net.TCPListener).File()
		if err != nil {
			return "", err
		}
		files = append(files, file)
		return listener.Addr().String(), nil
	}
	address, err := hand("127.0.0.1:0")
	if err != nil {
		return err
	}
	routes := networkRoutes(profile.NetworkAllow)
	forwards := []string{}
	for forward := range routes {
		if _, err := hand(forward); err != nil {
			return fmt.Errorf("network forward: %w", err)
		}
		forwards = append(forwards, forward)
	}
	command := exec.Command(profile.ProxyExecutable, "_network-proxy")
	command.ExtraFiles = files
	encodedRoutes, _ := json.Marshal(routes)
	encodedForwards, _ := json.Marshal(forwards)
	command.Env = []string{"GODEBUG=asyncpreemptoff=1", "FENBASE_NETWORK_ROUTES=" + string(encodedRoutes), "FENBASE_NETWORK_FORWARDS=" + string(encodedForwards)}
	command.Stderr = diagnostics
	if err = command.Start(); err != nil {
		return err
	}
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		profile.Environment = append(profile.Environment, name+"=http://"+address)
	}
	profile.Environment = append(profile.Environment, "NO_PROXY=127.0.0.1,localhost,::1", "no_proxy=127.0.0.1,localhost,::1", "NODE_USE_ENV_PROXY=1")
	profile.Environment = append(profile.Environment, "AGY_LLM_GATEWAY_PROXY_URL=http://"+address)
	return nil
}

func networkRoutes(allowed []string) map[string]string {
	routes := map[string]string{}
	addresses := map[string]string{}
	for _, destination := range allowed {
		host, port, err := net.SplitHostPort(destination)
		if err != nil {
			continue
		}
		address := addresses[host]
		if address == "" {
			address = fmt.Sprintf("127.0.0.%d", len(addresses)+2)
			if ip := net.ParseIP(host); ip != nil {
				if !ip.IsLoopback() {
					continue
				}
				address = host
			}
			addresses[host] = address
		}
		routes[net.JoinHostPort(address, port)] = destination
	}
	return routes
}

func networkHosts(allowed []string) string {
	content := "127.0.0.1 localhost\n::1 localhost\n"
	for address, destination := range networkRoutes(allowed) {
		ip, _, _ := net.SplitHostPort(address)
		host, _, _ := net.SplitHostPort(destination)
		if net.ParseIP(host) == nil {
			content += ip + " " + host + "\n"
		}
	}
	return content
}

func NetworkProxyMain() bool {
	if len(os.Args) != 2 || os.Args[1] != "_network-proxy" {
		return false
	}
	// The listeners were opened by the sandbox that started this process:
	// the proxy's own, then one for each forwarded destination.
	inherited := func(index int) net.Listener {
		file := os.NewFile(uintptr(4+index), "listener")
		listener, err := net.FileListener(file)
		file.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, "network proxy:", err)
			os.Exit(126)
		}
		return listener
	}
	listener := inherited(0)
	var lock sync.Mutex
	dial := func(destination string) (net.Conn, error) {
		lock.Lock()
		defer lock.Unlock()
		if err := unix.Sendmsg(3, []byte(destination), nil, nil, 0); err != nil {
			return nil, err
		}
		buffer, control := make([]byte, 4096), make([]byte, 128)
		count, rights, _, _, err := unix.Recvmsg(3, buffer, control, 0)
		if err != nil {
			return nil, err
		}
		if string(buffer[:count]) != "ok" {
			return nil, errors.New(string(buffer[:count]))
		}
		messages, err := unix.ParseSocketControlMessage(control[:rights])
		if err != nil || len(messages) != 1 {
			return nil, errors.New("missing broker socket")
		}
		fds, err := unix.ParseUnixRights(&messages[0])
		if err != nil || len(fds) != 1 {
			return nil, errors.New("invalid broker socket")
		}
		file := os.NewFile(uintptr(fds[0]), "upstream")
		defer file.Close()
		return net.FileConn(file)
	}
	var routes map[string]string
	json.Unmarshal([]byte(os.Getenv("FENBASE_NETWORK_ROUTES")), &routes)
	var forwards []string
	json.Unmarshal([]byte(os.Getenv("FENBASE_NETWORK_FORWARDS")), &forwards)
	for index, address := range forwards {
		destination := routes[address]
		forward := inherited(1 + index)
		go func(destination string) {
			for {
				client, err := forward.Accept()
				if err != nil {
					return
				}
				go func() {
					defer client.Close()
					upstream, err := dial(destination)
					if err != nil {
						fmt.Fprintf(os.Stderr, "network forward: destination=%q error=%q\n", destination, err)
						return
					}
					defer upstream.Close()
					go func() { io.Copy(upstream, client); upstream.Close() }()
					io.Copy(client, upstream)
				}()
			}
		}(destination)
	}
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		destination := request.URL.Host
		if request.Method == http.MethodConnect {
			destination = request.Host
		}
		if !strings.Contains(destination, ":") {
			destination = net.JoinHostPort(destination, "80")
		}
		upstream, err := dial(destination)
		if err != nil {
			fmt.Fprintf(os.Stderr, "network proxy: destination=%q error=%q\n", destination, err)
			if err.Error() == "destination denied" {
				http.Error(writer, "Connection blocked by Fenbase policy; ask the server administrator to check the session diagnostics.log and network_allow.", http.StatusForbidden)
			} else {
				http.Error(writer, "Connection unavailable; retry or ask the server administrator to check the session diagnostics.log.", http.StatusBadGateway)
			}
			return
		}
		defer upstream.Close()
		if request.Method == http.MethodConnect {
			client, buffer, err := writer.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer client.Close()
			fmt.Fprint(buffer, "HTTP/1.1 200 Connection Established\r\n\r\n")
			buffer.Flush()
			go func() { io.Copy(upstream, buffer); upstream.Close() }()
			io.Copy(client, upstream)
			return
		}
		request.RequestURI = ""
		request.Header.Del("Proxy-Authorization")
		if err = request.Write(upstream); err != nil {
			return
		}
		response, err := http.ReadResponse(bufio.NewReader(upstream), request)
		if err != nil {
			return
		}
		defer response.Body.Close()
		for key, values := range response.Header {
			for _, value := range values {
				writer.Header().Add(key, value)
			}
		}
		writer.WriteHeader(response.StatusCode)
		flusher, _ := writer.(http.Flusher)
		buffer := make([]byte, 32<<10)
		for {
			count, err := response.Body.Read(buffer)
			if count > 0 {
				if _, failure := writer.Write(buffer[:count]); failure != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
			if err != nil {
				return
			}
		}
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 64 << 10}
	server.Serve(listener)
	os.Exit(0)
	return true
}
