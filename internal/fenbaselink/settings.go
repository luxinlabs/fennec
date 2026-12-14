// Package fenbaselink is the one client connection layer the fen CLI, the
// daemon (and through it Fennec Desktop and the menu bar) use to reach a
// Fenbase server: kubeconfig-style contexts and their credentials, a
// long-lived connection that reconnects by itself, and session following that
// resumes from the last applied durable event sequence. The wire protocol,
// SCRAM handshake and URI grammar stay in package fenbase; this package only
// composes fenbase.ParseURI, fenbase.Dial and Client.Call.
package fenbaselink

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Environment overrides for one command. FENBASE_URI carries the password, so
// it never comes from argv; FENBASE_CONTEXT names a saved context;
// FENBASE_CONFIG points at another context file.
const (
	EnvURI     = "FENBASE_URI"
	EnvContext = "FENBASE_CONTEXT"
	EnvConfig  = "FENBASE_CONFIG"
)

// Where a resolved connection came from.
const (
	SourceFlag       = "flag"        // --context
	SourceEnv        = "env"         // FENBASE_URI
	SourceEnvContext = "env-context" // FENBASE_CONTEXT
	SourceCurrent    = "current"     // the current context in the config file
)

// ErrNotConfigured means there is no current context and no override.
var ErrNotConfigured = errors.New("not logged in to Fenbase: run fen fenbase login fennec://user@host/workspace")

// Context is one saved Fenbase connection. Server never holds the password:
// that lives in the separate credentials file under the same name.
type Context struct {
	Name             string `json:"name"`
	Server           string `json:"server"`
	InsecureLoopback bool   `json:"insecure_loopback,omitempty"`
	// Origin records how the server was created: "manual" or "runta".
	Origin string `json:"origin,omitempty"`
}

// Config is the shared context file, like a kubeconfig. The CLI, the daemon,
// Desktop and the menu bar all read and write this one file.
type Config struct {
	CurrentContext string `json:"current-context"`
	// Selected is the service choice every client shares (FEN-1380): while
	// true, new sessions start on the current context instead of Fennec.
	// A saved context alone never selects Fenbase.
	Selected bool      `json:"selected,omitempty"`
	Contexts []Context `json:"contexts"`
}

type credentials struct {
	Passwords map[string]string `json:"passwords"`
}

// Settings is a resolved connection ready for New. URI includes the password
// and is never returned over RPC or printed; use Redact.
type Settings struct {
	URI              string
	InsecureLoopback bool
	Origin           string
	Context          string
	Source           string
	// Home selects the Fennec home directory used for Runta credentials and SSH
	// keys when the URI tunnels through an SSH gateway. Empty uses os.UserHomeDir.
	Home string
	// DialSSH overrides the SSH gateway dialer (used by tests).
	DialSSH func(ctx context.Context, gw fenbase.SSHGateway) (*ssh.Client, error)
}

// Target parses the connection string with Fenbase's own grammar
// (fennec://user:pass@host[:port]/workspace, default port 7443).
func (settings Settings) Target() (fenbase.ConnectionURI, error) {
	return fenbase.ParseURI(strings.TrimSpace(settings.URI), settings.InsecureLoopback)
}

// ConfigPath is the context file: FENBASE_CONFIG when set to an absolute
// path, otherwise ~/.config/fennec/fenbase/config.json.
func ConfigPath(home string) string {
	if custom := os.Getenv(EnvConfig); custom != "" && filepath.IsAbs(custom) {
		return custom
	}
	return filepath.Join(home, ".config", "fennec", "fenbase", "config.json")
}

// CredentialsPath is the private password file next to the context file:
// config.json → config.credentials.json, mode 0600 in a 0700 directory.
func CredentialsPath(home string) string {
	return strings.TrimSuffix(ConfigPath(home), ".json") + ".credentials.json"
}

// Stamp changes whenever either file changes, so the daemon can notice a
// login or switch made by the CLI even if it missed the reload call.
func Stamp(home string) string {
	stamp := ""
	for _, path := range []string{ConfigPath(home), CredentialsPath(home)} {
		if info, err := os.Stat(path); err == nil {
			stamp += fmt.Sprintf("%d/%d;", info.ModTime().UnixNano(), info.Size())
		} else {
			stamp += "-;"
		}
	}
	return stamp
}

var contextName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:-]{0,79}$`)

// ValidName reports whether name can be a context name.
func ValidName(name string) bool { return contextName.MatchString(name) }

// LoadConfig reads the context file. A missing file is an empty Config.
func LoadConfig(home string) (Config, error) {
	var config Config
	if err := readJSON(ConfigPath(home), &config); err != nil {
		return Config{}, errors.New("invalid Fenbase context file " + ConfigPath(home))
	}
	return config, nil
}

func loadCredentials(home string) (credentials, error) {
	var stored credentials
	path := CredentialsPath(home)
	if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0) {
		return credentials{}, errors.New("Fenbase credentials file must be a private regular file (chmod 600 " + path + ")")
	}
	if err := readJSON(path, &stored); err != nil {
		return credentials{}, errors.New("invalid Fenbase credentials file")
	}
	if stored.Passwords == nil {
		stored.Passwords = map[string]string{}
	}
	return stored, nil
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// Find returns the named context.
func (config Config) Find(name string) (Context, bool) {
	for _, item := range config.Contexts {
		if item.Name == name {
			return item, true
		}
	}
	return Context{}, false
}

// DefaultName names a context after its workspace and server, like
// demo@fenbase.example, adding the port only when it is not the default.
// For SSH-gateway URIs it uses the SSH gateway user (e.g. Runta runtime ID)
// instead of loopback 127.0.0.1 so multiple cloud computers do not collide.
func DefaultName(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	host := parsed.Hostname()
	if sshParam := parsed.Query().Get("ssh"); sshParam != "" {
		if at := strings.LastIndex(sshParam, "@"); at > 0 {
			sshHost := sshParam[at+1:]
			if h, _, splitErr := net.SplitHostPort(sshHost); splitErr == nil {
				sshHost = h
			}
			if idx := strings.Index(sshHost, ".ssh."); idx > 0 {
				host = sshHost[:idx]
			} else {
				host = sshHost
			}
		}
	} else if port := parsed.Port(); port != "" && port != fenbase.DefaultPort {
		host += ":" + port
	}
	workspace := strings.TrimPrefix(parsed.Path, "/")
	name := host
	if workspace != "" {
		name = workspace + "@" + host
	}
	if len(name) > 80 {
		name = name[:80]
	}
	return name
}

// Login saves (or replaces) a context from a full connection string and makes
// it current. The password goes to the credentials file; the context file
// keeps the redacted server only. An empty name uses DefaultName.
func Login(home, raw, name string, insecureLoopback bool, origin string) (Context, error) {
	raw = strings.TrimSpace(raw)
	target, err := fenbase.ParseURI(raw, insecureLoopback)
	if err != nil {
		return Context{}, err
	}
	if target.Password == "" {
		return Context{}, errors.New("the connection string has no password")
	}
	if name == "" {
		name = DefaultName(raw)
	}
	if !ValidName(name) {
		return Context{}, fmt.Errorf("invalid context name %q", name)
	}
	config, err := LoadConfig(home)
	if err != nil {
		return Context{}, err
	}
	stored, err := loadCredentials(home)
	if err != nil {
		return Context{}, err
	}
	saved := Context{Name: name, Server: Redact(raw), InsecureLoopback: insecureLoopback, Origin: origin}
	replaced := false
	for index := range config.Contexts {
		if config.Contexts[index].Name == name {
			config.Contexts[index], replaced = saved, true
		}
	}
	if !replaced {
		config.Contexts = append(config.Contexts, saved)
	}
	config.CurrentContext = name
	stored.Passwords[name] = target.Password
	// Credentials first: a context without its password is unusable, a
	// password without its context is harmless and overwritten next time.
	if err := writePrivate(CredentialsPath(home), stored); err != nil {
		return Context{}, err
	}
	return saved, saveConfig(home, config)
}

// Use makes name the current context and selects it as the service for new
// sessions: choosing a context is choosing where work goes.
func Use(home, name string) error {
	config, err := LoadConfig(home)
	if err != nil {
		return err
	}
	if _, ok := config.Find(name); !ok {
		return fmt.Errorf("no Fenbase context %q; run fen fenbase context list", name)
	}
	config.CurrentContext = name
	config.Selected = true
	return saveConfig(home, config)
}

// SelectFennec sends new sessions back to Fennec. The current context stays
// saved, so its explicit commands (--context, fen fenbase ...) keep working.
func SelectFennec(home string) error {
	config, err := LoadConfig(home)
	if err != nil {
		return err
	}
	if !config.Selected {
		return nil
	}
	config.Selected = false
	return saveConfig(home, config)
}

// ServiceContext is the Fenbase context selected as the service for new
// sessions, or "" for Fennec. It reads only the shared file: environment
// overrides belong to one command, and the developer switch is the caller's
// to check.
func ServiceContext(home string) string {
	config, err := LoadConfig(home)
	if err != nil || !config.Selected {
		return ""
	}
	if _, ok := config.Find(config.CurrentContext); !ok {
		return ""
	}
	return config.CurrentContext
}

// Rename renames a context and its credentials, keeping it current if it was.
func Rename(home, from, to string) error {
	if !ValidName(to) {
		return fmt.Errorf("invalid context name %q", to)
	}
	config, err := LoadConfig(home)
	if err != nil {
		return err
	}
	if _, ok := config.Find(from); !ok {
		return fmt.Errorf("no Fenbase context %q", from)
	}
	if _, ok := config.Find(to); ok {
		return fmt.Errorf("Fenbase context %q already exists", to)
	}
	stored, err := loadCredentials(home)
	if err != nil {
		return err
	}
	for index := range config.Contexts {
		if config.Contexts[index].Name == from {
			config.Contexts[index].Name = to
		}
	}
	if config.CurrentContext == from {
		config.CurrentContext = to
	}
	if password, ok := stored.Passwords[from]; ok {
		stored.Passwords[to] = password
		delete(stored.Passwords, from)
	}
	if err := writePrivate(CredentialsPath(home), stored); err != nil {
		return err
	}
	return saveConfig(home, config)
}

// Delete logs out of a context: it removes the context and its password. If
// it was current, no context is current afterwards (fen context use picks
// another), so nothing silently switches to a different server.
func Delete(home, name string) error {
	config, err := LoadConfig(home)
	if err != nil {
		return err
	}
	if _, ok := config.Find(name); !ok {
		return fmt.Errorf("no Fenbase context %q", name)
	}
	stored, err := loadCredentials(home)
	if err != nil {
		return err
	}
	kept := config.Contexts[:0]
	for _, item := range config.Contexts {
		if item.Name != name {
			kept = append(kept, item)
		}
	}
	config.Contexts = kept
	if config.CurrentContext == name {
		config.CurrentContext = ""
		config.Selected = false
	}
	delete(stored.Passwords, name)
	if err := saveConfig(home, config); err != nil {
		return err
	}
	return writePrivate(CredentialsPath(home), stored)
}

func saveConfig(home string, config Config) error {
	sort.SliceStable(config.Contexts, func(i, j int) bool { return config.Contexts[i].Name < config.Contexts[j].Name })
	if config.Contexts == nil {
		config.Contexts = []Context{}
	}
	return writePrivate(ConfigPath(home), config)
}

// writePrivate atomically replaces path with value as JSON, mode 0600.
func writePrivate(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".fenbase-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Chmod(0600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(data, '\n')); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// Resolve picks the connection for one command: --context (contextFlag),
// then FENBASE_URI, then FENBASE_CONTEXT, then the current context.
// insecureLoopback only widens a FENBASE_URI override; saved contexts keep
// the choice made at login.
func Resolve(home, contextFlag string, insecureLoopback bool) (Settings, error) {
	if name := strings.TrimSpace(contextFlag); name != "" {
		return resolveContext(home, name, SourceFlag)
	}
	if value := strings.TrimSpace(os.Getenv(EnvURI)); value != "" {
		return Settings{URI: value, InsecureLoopback: insecureLoopback, Source: SourceEnv, Home: home}, nil
	}
	if name := strings.TrimSpace(os.Getenv(EnvContext)); name != "" {
		return resolveContext(home, name, SourceEnvContext)
	}
	return ResolveCurrent(home)
}

// ResolveCurrent ignores overrides: it is what the daemon (and so Desktop and
// the menu bar) connects to.
func ResolveCurrent(home string) (Settings, error) {
	config, err := LoadConfig(home)
	if err != nil {
		return Settings{}, err
	}
	if config.CurrentContext == "" {
		return Settings{}, ErrNotConfigured
	}
	return resolveContext(home, config.CurrentContext, SourceCurrent)
}

// Selected reports whether Resolve would pick a Fenbase connection without a
// --context flag. This is configuration information, never backend authorization.
func Selected(home string) bool {
	if os.Getenv(EnvURI) != "" || os.Getenv(EnvContext) != "" {
		return true
	}
	config, err := LoadConfig(home)
	return err == nil && config.CurrentContext != ""
}

func resolveContext(home, name, source string) (Settings, error) {
	config, err := LoadConfig(home)
	if err != nil {
		return Settings{}, err
	}
	saved, ok := config.Find(name)
	if !ok {
		return Settings{}, fmt.Errorf("no Fenbase context %q; run fen fenbase context list", name)
	}
	stored, err := loadCredentials(home)
	if err != nil {
		return Settings{}, err
	}
	password := stored.Passwords[name]
	if password == "" {
		return Settings{}, fmt.Errorf("no saved password for Fenbase context %q; run fen fenbase login again", name)
	}
	uri, err := WithPassword(saved.Server, password)
	if err != nil {
		return Settings{}, err
	}
	return Settings{URI: uri, InsecureLoopback: saved.InsecureLoopback, Origin: saved.Origin, Context: name, Source: source, Home: home}, nil
}

// WithPassword fills in a password read separately (from a prompt or stdin)
// when the connection string has none.
func WithPassword(raw, password string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User == nil {
		return "", errors.New("invalid fennec connection URI")
	}
	if _, set := parsed.User.Password(); set || password == "" {
		return parsed.String(), nil
	}
	parsed.User = url.UserPassword(parsed.User.Username(), password)
	return parsed.String(), nil
}

// HasPassword reports whether the connection string carries a password.
func HasPassword(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User == nil {
		return false
	}
	_, set := parsed.User.Password()
	return set
}

// Redact returns the connection string without its password, safe for
// status output, logs, the context file and RPC replies:
// fennec://user@host[:port]/workspace[?ssh=user@gateway[:port]].
func Redact(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "fennec" || parsed.Host == "" {
		return ""
	}
	user := ""
	if parsed.User != nil {
		user = url.User(parsed.User.Username()).String() + "@"
	}
	out := "fennec://" + user + parsed.Host + "/" + strings.TrimPrefix(parsed.Path, "/")
	if sshParam := parsed.Query().Get("ssh"); sshParam != "" {
		out += "?ssh=" + sshParam
	}
	return out
}
