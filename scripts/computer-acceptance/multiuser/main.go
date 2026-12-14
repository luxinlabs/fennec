package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"fennec/internal/board"
	"fennec/internal/computer"
)

func main() {
	upstream := flag.String("upstream", "", "Loopback SSH forward to the cloud computer service")
	browser := flag.String("browser", "", "Real cloud browser session ID")
	output := flag.String("output", "", "Private acceptance artifact directory")
	label := flag.String("label", "", "Test macOS user label")
	flag.Parse()
	host, _, err := net.SplitHostPort(*upstream)
	if err != nil || host != "127.0.0.1" || *output == "" || *label == "" {
		panic("loopback upstream, output and user label required")
	}
	if err := os.MkdirAll(*output, 0700); err != nil {
		panic(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		panic(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/fennec/ipc/computer.endpoint")); !os.IsNotExist(err) {
		panic("an existing computer endpoint must be preserved before this isolated probe")
	}
	fixtureHome, err := os.MkdirTemp(*output, "board-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(fixtureHome)
	store := board.Store{Home: fixtureHome, Role: "cloud"}
	project, err := store.CreateProject(board.Project{Name: "Browser " + *label, Key: "BROW", Description: "Isolated multiuser browser transport acceptance"})
	if err != nil {
		panic(err)
	}
	if _, err := store.PostComputer(project.ID, "Live cloud browser for "+*label, *browser); err != nil {
		panic(err)
	}
	responses := map[string]json.RawMessage{}
	paths := []string{"/v1/projects", "/v1/agents", "/v1/usage"}
	base := "/v1/projects/" + project.ID
	for _, suffix := range []string{"", "/ingestions", "/requests", "/requests/index", "/main/head", "/main/last/30", "/main/bare/last/30"} {
		paths = append(paths, base+suffix)
	}
	for _, path := range paths {
		request := httptest.NewRequest("GET", path, nil)
		request.Host = "board.fennec"
		response := httptest.NewRecorder()
		store.Handler().ServeHTTP(response, request)
		if response.Code == 200 {
			responses[path] = response.Body.Bytes()
		}
	}
	fixture, err := json.Marshal(map[string]any{"responses": responses, "profile": map[string]any{"display_name": *label}})
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(*output, "fixture.json"), fixture, 0600); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(*output, "project"), []byte(project.ID), 0600); err != nil {
		panic(err)
	}
	fmt.Printf("user=%s uid=%d project=%s browser=%s\n", *label, os.Getuid(), project.ID, *browser)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := computer.ServeLocal(ctx, home, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", *upstream)
	}); err != nil {
		panic(err)
	}
}
