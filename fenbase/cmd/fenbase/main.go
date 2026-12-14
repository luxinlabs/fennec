package main

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"fennec/internal/tailnet"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	if fenbase.NetworkProxyMain() || fenbase.SandboxMain() || fenbase.OpenCodeBridgeMain() || fenbase.MachineCLIMain() || fenbase.LoginMain() || fenbase.TerminalMain() || fenbase.AttachMain() {
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fenbase:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return errors.New("usage: fenbase init|user-add|serve|connect|worker|harnesses")
	}
	command := os.Args[1]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	directory := flags.String("data", "", "server data directory")
	username := flags.String("user", "", "account name")
	uriValue := flags.String("uri", "", "fennec connection URI (prefer FENBASE_URI)")
	insecure := flags.Bool("insecure-loopback", false, "allow cleartext on loopback only")
	operation := flags.String("op", "workspace.list", "protocol operation")
	session := flags.String("session", "", "session ID")
	input := flags.String("json", "{}", "operation JSON")
	inputFile := flags.String("json-file", "", "private operation JSON file; keeps credentials out of argv")
	responseFile := flags.String("response-file", "", "create a private response file instead of printing JSON")
	name := flags.String("name", "worker", "worker name")
	work := flags.String("work", "", "dedicated worker scratch directory")
	admin := flags.Bool("admin", false, "user-add: make the account a server administrator")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	switch command {
	case "tailnet-up":
		if *directory == "" {
			return errors.New("--data required")
		}
		return tailnet.RunUp(ctx, *directory)
	case "execute-job":
		return fenbase.ExecuteJob(os.Stdin, os.Stdout)
	case "init", "user-add":
		if *directory == "" || *username == "" {
			return errors.New("--data and --user required; read password from stdin")
		}
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 1026))
		if err != nil {
			return err
		}
		password := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
		if command == "init" {
			return fenbase.Init(*directory, *username, password)
		}
		store, err := fenbase.OpenStore(*directory)
		if err != nil {
			return err
		}
		defer store.Close()
		return store.AddUser(*username, password, *admin)
	case "harnesses":
		return json.NewEncoder(os.Stdout).Encode(fenbase.HarnessCatalog())
	case "serve":
		if *directory == "" {
			return errors.New("--data required")
		}
		data, err := os.ReadFile(filepath.Join(*directory, "config.json"))
		if err != nil {
			return err
		}
		var config fenbase.Config
		if err = json.Unmarshal(data, &config); err != nil {
			return err
		}
		if *insecure {
			config.InsecureLoopback = true
		}
		if config.InsecureLoopback {
			host, _, err := net.SplitHostPort(config.Listen)
			if err != nil || !net.ParseIP(host).IsLoopback() {
				return errors.New("cleartext listener must be loopback")
			}
		} else if config.TLSCert == "" || config.TLSKey == "" {
			return errors.New("TLS certificate/key required (or explicit --insecure-loopback for development)")
		}
		store, err := fenbase.OpenStore(*directory)
		if err != nil {
			return err
		}
		defer store.Close()
		server := fenbase.NewServer(store, config)
		defer server.Close()
		server.Start(ctx)
		httpServer := &http.Server{Addr: config.Listen, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
		go func() {
			<-ctx.Done()
			shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			httpServer.Shutdown(shutdown)
		}()
		scheme := "https"
		if config.InsecureLoopback {
			scheme = "http"
		}
		fmt.Fprintf(os.Stderr, "fenbase: serving %s; administrator dashboard at %s://%s/admin/\n", config.Listen, scheme, config.Listen)
		if config.InsecureLoopback {
			err = httpServer.ListenAndServe()
		} else {
			err = httpServer.ListenAndServeTLS(config.TLSCert, config.TLSKey)
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case "connect", "worker":
		if *operation == "provider.credential.watch" && *responseFile == "" {
			return errors.New("credential responses require --response-file")
		}
		raw := *uriValue
		if raw == "" {
			raw = os.Getenv("FENBASE_URI")
		}
		uri, err := fenbase.ParseURI(raw, *insecure)
		if err != nil {
			return err
		}
		if uri.Password == "" {
			password, err := io.ReadAll(io.LimitReader(os.Stdin, 1026))
			if err != nil {
				return err
			}
			uri.Password = strings.TrimSpace(string(password))
		}
		client, err := fenbase.Dial(ctx, uri)
		if err != nil {
			return err
		}
		defer client.Close()
		if command == "worker" {
			if *work == "" {
				return errors.New("--work requires a dedicated execution scratch directory")
			}
			return fenbase.RunWorker(ctx, client, *name, *work)
		}
		var request any
		if *inputFile != "" {
			info, err := os.Lstat(*inputFile)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 12<<20 {
				return errors.New("operation file must be private, regular, and at most 12 MiB")
			}
			data, err := os.ReadFile(*inputFile)
			if err != nil {
				return err
			}
			*input = string(data)
		}
		if err = json.Unmarshal([]byte(*input), &request); err != nil {
			return err
		}
		var response any
		if err = client.Call(ctx, *operation, *session, request, &response); err != nil {
			return err
		}
		if *responseFile != "" {
			output, err := os.OpenFile(*responseFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			writeErr := json.NewEncoder(output).Encode(response)
			closeErr := output.Close()
			if writeErr != nil {
				return writeErr
			}
			if closeErr != nil {
				return closeErr
			}
		} else if err = json.NewEncoder(os.Stdout).Encode(response); err != nil {
			return err
		}
		if *operation == "session.attach" {
			for {
				select {
				case <-ctx.Done():
					return nil
				case event, open := <-client.Events():
					if !open {
						return errors.New("connection closed")
					}
					json.NewEncoder(os.Stdout).Encode(event)
				}
			}
		}
		return nil
	}
	return errors.New("unknown command")
}
