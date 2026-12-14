package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/account"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	"fennec/internal/runta"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
)

// Experimental commands are hidden under fen fenbase: fen fenbase login saves a connection as a context
// and makes it current, everyday commands (fen fenbase attach, fen fenbase call) use the
// current context, and fen fenbase context lists, switches, renames and deletes them.
// The CLI, the daemon, Desktop and the menu bar share one context file.
const fenbaseContextHelp = `Fenbase contexts (like kubectl contexts)

  fen fenbase login [--name NAME] [--password-stdin] [--insecure-loopback] [--offline] fennec://user[:pass]@host[:port]/workspace[?ssh=fenbase@runtime.ssh.runta.com]
  fen fenbase login [--name NAME] -          read the whole connection string from stdin
      Verify the server, save it as a context and make it current. Without a
      password in the string, fen asks for it (or reads it from stdin with
      --password-stdin). The default name is workspace@host (or workspace@runtime
      when tunneling over ?ssh=).
  Hosted creation is disabled.
  fen fenbase context list [--json]          * marks the current context
  fen fenbase context current [--check]      print the current context; --check connects
  fen fenbase context use NAME
  fen fenbase context use --fennec           send new sessions back to Fennec (contexts stay saved)
  fen fenbase context rename NAME NEW-NAME
  fen fenbase context delete NAME            same as fen fenbase logout NAME
  fen fenbase logout NAME                    forget a context and its password (fen logout signs out of Runta)
  fen fenbase sessions [--context NAME]      list sessions in this context
  fen sessions --context NAME                explicitly list a Fenbase context
  fen fenbase attach [--context NAME] [--after N] [--json] <session-id>
  fen fenbase call [--context NAME] [--session ID] OPERATION [JSON | -]
  fen fenbase admin status|sessions|workspaces|dashboard [--json]   server administrators; see fen fenbase admin --help

One command can use another server: --context NAME, FENBASE_URI (a full
connection string) or FENBASE_CONTEXT, in that order, before the current
context. Files: ~/.config/fennec/fenbase/config.json (contexts, no passwords)
and config.credentials.json (passwords, mode 0600); FENBASE_CONFIG moves both.
`

// parseInterspersed lets flags follow positional arguments, as in
// fen fenbase login fennec://… --name work.
func parseInterspersed(flags *flag.FlagSet, arguments []string) ([]string, error) {
	var positional []string
	for {
		if err := flags.Parse(arguments); err != nil {
			return nil, err
		}
		arguments = flags.Args()
		if len(arguments) == 0 {
			return positional, nil
		}
		if arguments[0] == "--" {
			return append(positional, arguments[1:]...), nil
		}
		positional = append(positional, arguments[0])
		arguments = arguments[1:]
	}
}

func fenbaseLogin(arguments []string, input *os.File, output io.Writer) error {
	usage := errors.New("usage: fen fenbase login [--name NAME] [--password-stdin] [--insecure-loopback] [--offline] fennec://user@host[:port]/workspace | -")
	flags := flag.NewFlagSet("fen fenbase login", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "context name (default workspace@host)")
	passwordStdin := flags.Bool("password-stdin", false, "read the password from stdin")
	insecure := flags.Bool("insecure-loopback", false, "allow a loopback server without TLS")
	offline := flags.Bool("offline", false, "save without verifying the server")
	positional, err := parseInterspersed(flags, arguments)
	if err != nil || len(positional) != 1 {
		return usage
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reader := bufio.NewReader(io.LimitReader(input, 4096))
	readLine := func() string {
		line, _ := reader.ReadString('\n')
		return strings.TrimRight(line, "\r\n")
	}
	raw := positional[0]
	if raw == "-" {
		if *passwordStdin {
			return errors.New("--password-stdin needs the connection string as an argument")
		}
		raw = readLine()
	}
	if !fenbaselink.HasPassword(raw) {
		password := ""
		switch {
		case *passwordStdin:
			password = readLine()
		case isTerminal(input):
			fmt.Fprintf(os.Stderr, "Password for %s: ", strings.TrimPrefix(fenbaselink.Redact(raw), "fennec://"))
			secret, readErr := term.ReadPassword(int(input.Fd()))
			fmt.Fprintln(os.Stderr)
			if readErr != nil {
				return readErr
			}
			password = string(secret)
		default:
			return errors.New("the connection string has no password: add --password-stdin, or run fen fenbase login in a terminal")
		}
		if raw, err = fenbaselink.WithPassword(raw, password); err != nil {
			return err
		}
	}
	settings := fenbaselink.Settings{URI: raw, InsecureLoopback: *insecure, Home: home}
	if _, err := settings.Target(); err != nil {
		return err
	}
	if !*offline {
		status, err := verifyFenbase(settings, 15*time.Second)
		if err != nil {
			return fmt.Errorf("could not log in to %s: %w (use --offline to save anyway)", status.Target, err)
		}
	}
	saved, err := fenbaselink.Login(home, raw, *name, *insecure, "manual")
	if err != nil {
		return err
	}
	notifyDaemonFenbase()
	_, err = fmt.Fprintf(output, "Logged in to %s as context %q, now current. It is available to explicitly selected experimental sessions.\n", saved.Server, saved.Name)
	return err
}

// verifyFenbase completes one authenticated connection, then closes it.
func verifyFenbase(settings fenbaselink.Settings, timeout time.Duration) (fenbaselink.Status, error) {
	link, err := fenbaselink.New(settings)
	if err != nil {
		return fenbaselink.Status{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	link.Start(ctx)
	defer link.Close()
	_, err = link.Wait(ctx)
	return link.Status(), err
}

func fenContextCommand(arguments []string, output io.Writer) error {
	if len(arguments) == 0 || arguments[0] == "--help" || arguments[0] == "-h" || arguments[0] == "help" {
		_, err := io.WriteString(output, fenbaseContextHelp)
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	changed := func(message string, err error) error {
		if err != nil {
			return err
		}
		notifyDaemonFenbase()
		_, err = fmt.Fprintln(output, message)
		return err
	}
	switch command, rest := arguments[0], arguments[1:]; command {
	case "list", "ls":
		if len(rest) > 1 || len(rest) == 1 && rest[0] != "--json" {
			return errors.New("usage: fen fenbase context list [--json]")
		}
		config, err := fenbaselink.LoadConfig(home)
		if err != nil {
			return err
		}
		if len(rest) == 1 {
			return json.NewEncoder(output).Encode(config)
		}
		if len(config.Contexts) == 0 {
			_, err = fmt.Fprintln(output, "No Fenbase contexts. Run fen fenbase login fennec://user@host/workspace.")
			return err
		}
		table := tabwriter.NewWriter(output, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "CURRENT\tNAME\tSERVER")
		for _, item := range config.Contexts {
			mark := ""
			if item.Name == config.CurrentContext {
				mark = "*"
			}
			fmt.Fprintf(table, "%s\t%s\t%s\n", mark, item.Name, item.Server)
		}
		return table.Flush()
	case "current":
		if len(rest) > 1 || len(rest) == 1 && rest[0] != "--check" {
			return errors.New("usage: fen fenbase context current [--check]")
		}
		config, err := fenbaselink.LoadConfig(home)
		if err != nil {
			return err
		}
		if config.CurrentContext == "" {
			return errors.New("no current Fenbase context: run fen fenbase login, or fen fenbase context use NAME")
		}
		if len(rest) == 0 {
			_, err = fmt.Fprintln(output, config.CurrentContext)
			return err
		}
		settings, err := fenbaselink.ResolveCurrent(home)
		if err != nil {
			return err
		}
		status, verifyErr := verifyFenbase(settings, 15*time.Second)
		line := fmt.Sprintf("%s\t%s\t%s", config.CurrentContext, status.Target, status.State)
		if verifyErr != nil {
			line += "\t" + verifyErr.Error()
		}
		if _, err := fmt.Fprintln(output, line); err != nil {
			return err
		}
		return verifyErr
	case "use", "use-context":
		if len(rest) != 1 {
			return errors.New("usage: fen fenbase context use NAME | --fennec")
		}
		if rest[0] == "--fennec" {
			return changed("New sessions start on Fennec.", fenbaselink.SelectFennec(home))
		}
		return changed(fmt.Sprintf("Switched to Fenbase context %q.", rest[0]), fenbaselink.Use(home, rest[0]))
	case "rename":
		if len(rest) != 2 {
			return errors.New("usage: fen fenbase context rename NAME NEW-NAME")
		}
		return changed(fmt.Sprintf("Renamed Fenbase context %q to %q.", rest[0], rest[1]), fenbaselink.Rename(home, rest[0], rest[1]))
	case "create":
		return fenContextCreate(home, rest, output)
	case "delete", "rm":
		if len(rest) != 1 {
			return errors.New("usage: fen fenbase context delete NAME")
		}
		return fenbaseLogout(home, rest[0], output)
	}
	return fmt.Errorf("unknown fen fenbase context command %q; run fen fenbase context --help", arguments[0])
}

func fenContextCreate(home string, arguments []string, output io.Writer) error {
	if !fenbaseHostedCreateEnabled {
		return errors.New("hosted Fenbase creation is disabled")
	}
	usage := errors.New("usage: fen fenbase context create [--name NAME] [--workspace WS] [--user USER] [--context CTX] [--binary PATH] [--json]")
	flags := flag.NewFlagSet("fen fenbase context create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("name", "Fenbase", "Runta cloud computer display name")
	workspace := flags.String("workspace", "default", "initial Fenbase workspace name")
	user := flags.String("user", "owner", "initial Fenbase admin user")
	contextName := flags.String("context", "", "context name (default workspace@runtime-id)")
	binaryPath := flags.String("binary", "", "path to Linux fenbase binary to upload if not pre-installed")
	asJSON := flags.Bool("json", false, "output JSON")
	positional, err := parseInterspersed(flags, arguments)
	if err != nil || len(positional) != 0 {
		return usage
	}
	executable, _ := os.Executable()
	env := runta.ActiveEnvironment(home)
	creds := &account.ScopedCredentials{
		Base:  defaultBaseCredentials(home, executable),
		Scope: func() string { return env.API },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	token, err := creds.Read(ctx)
	if err != nil || strings.TrimSpace(token) == "" {
		return fmt.Errorf("sign in to Runta first for %s (run fen login)", env.API)
	}
	result, err := createHostedFenbase(ctx, home, token, hostedCreateOptions{
		Name:       *name,
		Workspace:  *workspace,
		User:       *user,
		Context:    *contextName,
		BinaryPath: *binaryPath,
	})
	if err != nil {
		return err
	}
	notifyDaemonFenbase()
	if *asJSON {
		return json.NewEncoder(output).Encode(result)
	}
	_, err = fmt.Fprintf(output, "Created Fenbase on Runta cloud computer %s as context %q (now current).\nConnection string (save it now; password is not stored in config.json):\n  %s\n", result.RuntimeID, result.Context, result.URI)
	return err
}

func fenbaseLogout(home, name string, output io.Writer) error {
	config, err := fenbaselink.LoadConfig(home)
	if err != nil {
		return err
	}
	wasCurrent := config.CurrentContext == name
	if err := fenbaselink.Delete(home, name); err != nil {
		return err
	}
	notifyDaemonFenbase()
	message := fmt.Sprintf("Logged out of Fenbase context %q.", name)
	if wasCurrent {
		message += " No context is current now; run fen fenbase context use NAME or fen fenbase login."
	}
	_, err = fmt.Fprintln(output, message)
	return err
}

func fenCallCommand(arguments []string, input io.Reader, output io.Writer) error {
	usage := errors.New("usage: fen fenbase call [--context NAME] [--session ID] OPERATION [JSON | -]")
	flags := flag.NewFlagSet("fen fenbase call", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	contextName := flags.String("context", "", "Fenbase context for this command")
	insecure := flags.Bool("insecure-loopback", false, "allow a loopback FENBASE_URI without TLS")
	session := flags.String("session", "", "session ID")
	positional, err := parseInterspersed(flags, arguments)
	if err != nil || len(positional) < 1 || len(positional) > 2 {
		return usage
	}
	operation := positional[0]
	if operation == "session.attach" {
		return errors.New("use fen fenbase attach <session-id> to follow a session")
	}
	data := []byte("{}")
	if len(positional) == 2 {
		data = []byte(positional[1])
		if positional[1] == "-" {
			if data, err = io.ReadAll(io.LimitReader(input, 1<<20)); err != nil {
				return err
			}
		}
	}
	var params json.RawMessage
	if err := json.Unmarshal(data, &params); err != nil {
		return errors.New("invalid operation JSON")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	settings, err := fenbaselink.Resolve(home, *contextName, *insecure)
	if err != nil {
		return err
	}
	link, err := fenbaselink.New(settings)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	link.Start(ctx)
	defer link.Close()
	var result json.RawMessage
	if err := link.Call(ctx, operation, *session, params, &result); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(result)
}

// notifyDaemonFenbase asks a running daemon to reload the current context so
// Desktop and the menu bar switch at once. Without a daemon there is nothing
// to tell: it reads the context file when it starts, and it also notices a
// changed file on its next fenbase.status.
func notifyDaemonFenbase() {
	socket, err := controlSocket()
	if err != nil {
		return
	}
	if _, err := os.Stat(socket); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = (control.Client{Socket: socket}).Call(ctx, "fenbase.reload", map[string]any{}, nil)
}

// Read only the developer switch, never contexts or credentials. Do not use
// newDesktopSettings here: CLI dispatch must not initialize or migrate settings.
func fenbaseCLIEnabled(home string) bool {
	raw, err := os.ReadFile(filepath.Join(home, ".config/fennec/settings.json"))
	if err != nil {
		return false
	}
	preferences := desktopPreferences{Theme: "system", Language: "system"}
	return json.Unmarshal(raw, &preferences) == nil && validDesktop(preferences) && preferences.Fenbase
}

func fenbaseDispatch(arguments []string, output io.Writer) (bool, error) {
	if len(arguments) == 0 {
		return false, nil
	}
	hidden := arguments[0] == "fenbase"
	explicitAttach := arguments[0] == "attach" && fenbaseAttachWanted("", arguments[1:])
	explicitSessions := arguments[0] == "sessions" && fenbaseAttachWanted("", arguments[1:])
	if !hidden && !explicitAttach && !explicitSessions {
		return fenbaseServiceDispatch(arguments, output)
	}
	home, err := os.UserHomeDir()
	if err != nil || !fenbaseCLIEnabled(home) {
		if hidden {
			return true, errors.New("fenbase_disabled")
		}
		return false, nil
	}
	if explicitSessions {
		return true, fenbaseListCommand(arguments[1:], output)
	}
	if explicitAttach {
		return true, fenbaseAttach(arguments[1:], os.Stdin, output)
	}
	arguments = arguments[1:]
	if len(arguments) == 0 || arguments[0] == "help" || arguments[0] == "--help" || arguments[0] == "-h" {
		_, err := io.WriteString(output, fenbaseContextHelp)
		return true, err
	}
	switch arguments[0] {
	case "login":
		return true, fenbaseLogin(arguments[1:], os.Stdin, output)
	case "logout":
		if len(arguments) != 2 {
			return true, errors.New("usage: fen fenbase logout NAME")
		}
		return true, fenbaseLogout(home, arguments[1], output)
	case "context", "contexts":
		return true, fenContextCommand(arguments[1:], output)
	case "call":
		return true, fenCallCommand(arguments[1:], os.Stdin, output)
	case "admin":
		return true, fenAdminCommand(arguments[1:], output)
	case "sessions":
		return true, fenbaseListCommand(arguments[1:], output)
	case "attach":
		return true, fenbaseAttach(arguments[1:], os.Stdin, output)
	}
	return true, fmt.Errorf("unknown fen fenbase command %q; run fen fenbase --help", arguments[0])
}

// Listing, like attach, opts in explicitly; a saved context never reroutes fen.
func fenbaseListCommand(arguments []string, output io.Writer) error {
	flags := flag.NewFlagSet("fen fenbase sessions", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("context", "", "Fenbase context for this command")
	insecure := flags.Bool("insecure-loopback", false, "allow a loopback server without TLS")
	flags.Bool("json", false, "emit JSON (the default)")
	positional, err := parseInterspersed(flags, arguments)
	if err != nil || len(positional) != 0 {
		return errors.New("usage: fen fenbase sessions [--context NAME] [--json]")
	}
	args := []string{"sessions.list"}
	if *name != "" {
		args = append(args, "--context", *name)
	}
	if *insecure {
		args = append(args, "--insecure-loopback")
	}
	return fenCallCommand(args, strings.NewReader(""), output)
}

// fenbaseServiceDispatch gives fen sessions and fen attach the selected
// service as their default (FEN-1380): with a Fenbase context selected, the
// list is that server's, and an ID it knows attaches there. Sessions still
// running on Fennec keep attaching as before. Nothing but settings.json is
// read while the developer switch is off.
func fenbaseServiceDispatch(arguments []string, output io.Writer) (bool, error) {
	if arguments[0] != "sessions" && (arguments[0] != "attach" || len(arguments) != 2) {
		return false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, nil
	}
	name := fenbaseServiceContext(home)
	if name == "" {
		return false, nil
	}
	if arguments[0] == "sessions" {
		return true, fenbaseListCommand(append([]string{"--context", name}, arguments[1:]...), output)
	}
	if !fenbaseServiceHasSession(name, arguments[1]) {
		return false, nil
	}
	return true, fenbaseAttach([]string{"--context", name, arguments[1]}, os.Stdin, output)
}

// fenbaseServiceHasSession asks the running daemon, which already holds the
// connection; without it the ordinary attach answers.
func fenbaseServiceHasSession(name, id string) bool {
	canonical, err := canonicalFenbaseSessionID(id)
	if err != nil {
		return false
	}
	socket, err := controlSocket()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var listing struct {
		Terminals []struct {
			ID string `json:"id"`
		} `json:"terminals"`
	}
	params := map[string]string{"backend": "fenbase", "expected_runtime_id": fenbaseRuntimePrefix + name}
	if (control.Client{Socket: socket}).Call(ctx, "sessions.list", params, &listing) != nil {
		return false
	}
	want := normalizeFenbaseSessionID(canonical)
	for _, terminal := range listing.Terminals {
		if normalizeFenbaseSessionID(terminal.ID) == want {
			return true
		}
	}
	return false
}
