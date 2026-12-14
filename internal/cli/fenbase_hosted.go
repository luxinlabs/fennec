package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fennec/fenbase"
	"fennec/internal/cloudtarget"
	"fennec/internal/fenbaselink"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	hostruntime "runtime"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type hostedCreateOptions struct {
	Name       string
	Workspace  string
	User       string
	Context    string
	BinaryPath string
}

type hostedCreateResult struct {
	RuntimeID string `json:"runtime_id"`
	Context   string `json:"context"`
	Server    string `json:"server"`
	URI       string `json:"uri"`
}

func createHostedFenbase(ctx context.Context, home, token string, opts hostedCreateOptions) (hostedCreateResult, error) {
	if strings.TrimSpace(token) == "" {
		return hostedCreateResult{}, errors.New("sign in to Runta first (run fen login)")
	}
	displayName := strings.TrimSpace(opts.Name)
	if displayName == "" {
		displayName = "Fenbase"
	}
	user := strings.TrimSpace(opts.User)
	if user == "" {
		user = "owner"
	}
	workspace := strings.TrimSpace(opts.Workspace)
	if workspace == "" {
		workspace = "default"
	}
	if opts.Context != "" && !fenbaselink.ValidName(opts.Context) {
		return hostedCreateResult{}, fmt.Errorf("invalid context name %q", opts.Context)
	}
	// Validate user and workspace names before creating a cloud computer.
	env := runta.ActiveEnvironment(home)
	if _, err := fenbase.ParseURI(fmt.Sprintf("fennec://%s:placeholder-password@127.0.0.1:%s/%s?ssh=%s@check.%s", user, fenbase.DefaultPort, workspace, fenbase.RestrictedSSHUser, env.SSHHost), false); err != nil {
		return hostedCreateResult{}, err
	}

	client := runta.NewClient(home, strings.TrimSpace(token))
	client.ResolveCreateShape = client.CurrentPlanShape

	rt, err := client.CreateIsolated(ctx, displayName)
	if err != nil {
		return hostedCreateResult{}, fmt.Errorf("create Runta cloud computer: %w", err)
	}
	if rt.Status != "running" || rt.Degraded || !rt.SSHEnabled {
		if err := client.WaitReady(ctx, rt.ID, nil); err != nil {
			return hostedCreateResult{}, fmt.Errorf("wait for cloud computer %s: %w", rt.ID, err)
		}
	}

	sshClient, err := client.Connect(ctx, rt.ID, cloudtarget.RuntaDir(home))
	if err != nil {
		return hostedCreateResult{}, fmt.Errorf("connect to cloud computer %s via %s: %w", rt.ID, env.SSHHost, err)
	}
	defer sshClient.Close()

	remoteBin, err := ensureRemoteFenbaseBinary(ctx, sshClient, home, opts.BinaryPath)
	if err != nil {
		return hostedCreateResult{}, err
	}

	password, err := randomFenbasePassword()
	if err != nil {
		return hostedCreateResult{}, err
	}

	if err := initAndStartRemoteFenbase(ctx, sshClient, remoteBin, user, password); err != nil {
		return hostedCreateResult{}, err
	}

	if err := setupRestrictedFenbaseSSH(ctx, sshClient, home, rt.ID); err != nil {
		return hostedCreateResult{}, err
	}

	if err := waitForRemoteFenbasePort(ctx, sshClient, "127.0.0.1:"+fenbase.DefaultPort); err != nil {
		return hostedCreateResult{}, err
	}

	// Create the initial workspace over the restricted "fenbase" SSH tunnel.
	sshDest := fmt.Sprintf("%s@%s.%s", fenbase.RestrictedSSHUser, rt.ID, env.SSHHost)
	mgmtURI := fmt.Sprintf("fennec://%s:%s@127.0.0.1:%s/?ssh=%s", user, password, fenbase.DefaultPort, sshDest)
	if err := createInitialWorkspace(ctx, home, mgmtURI, workspace); err != nil {
		return hostedCreateResult{}, fmt.Errorf("create initial workspace %q: %w", workspace, err)
	}

	wsURI := fmt.Sprintf("fennec://%s:%s@127.0.0.1:%s/%s?ssh=%s", user, password, fenbase.DefaultPort, workspace, sshDest)
	if _, err := verifyFenbase(fenbaselink.Settings{URI: wsURI, Home: home, Origin: "runta"}, 20*time.Second); err != nil {
		return hostedCreateResult{}, fmt.Errorf("verify Fenbase connection over SSH gateway: %w", err)
	}

	saved, err := fenbaselink.Login(home, wsURI, opts.Context, false, "runta")
	if err != nil {
		return hostedCreateResult{}, err
	}
	return hostedCreateResult{
		RuntimeID: rt.ID,
		Context:   saved.Name,
		Server:    saved.Server,
		URI:       wsURI,
	}, nil
}

func randomFenbasePassword() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func sshRunOutput(ctx context.Context, client *ssh.Client, command string, stdin []byte) ([]byte, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	if stdin != nil {
		session.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	if err := session.Run(command); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return stdout.Bytes(), fmt.Errorf("%w: %s", err, msg)
		}
		return stdout.Bytes(), err
	}
	return stdout.Bytes(), nil
}

func ensureRemoteFenbaseBinary(ctx context.Context, client *ssh.Client, home, explicitPath string) (string, error) {
	out, err := sshRunOutput(ctx, client, `if [ -x "$HOME/.local/fennec/bin/fenbase" ]; then printf '%s\n' "$HOME/.local/fennec/bin/fenbase"; elif command -v fenbase >/dev/null 2>&1; then command -v fenbase; fi`, nil)
	if err == nil {
		if existing := strings.TrimSpace(string(out)); existing != "" {
			return existing, nil
		}
	}

	archOut, err := sshRunOutput(ctx, client, "uname -m", nil)
	if err != nil {
		return "", fmt.Errorf("detect cloud computer architecture: %w", err)
	}
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[strings.TrimSpace(string(archOut))]
	if arch == "" {
		return "", fmt.Errorf("unsupported cloud computer architecture %q", strings.TrimSpace(string(archOut)))
	}

	localPath := findLocalFenbaseBinary(home, arch, explicitPath)
	if localPath == "" {
		return "", fmt.Errorf("fenbase binary is not pre-installed on the Runta cloud computer and no local fenbase-linux-%s binary was found (set FENBASE_BINARY or build ./fenbase/cmd/fenbase)", arch)
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", fmt.Errorf("read local fenbase binary %s: %w", localPath, err)
	}
	if len(data) < 4 || !bytes.Equal(data[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return "", fmt.Errorf("local fenbase binary %s is not a Linux ELF executable", localPath)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])

	var compressed bytes.Buffer
	gz, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	if err != nil {
		return "", err
	}
	if _, err := gz.Write(data); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}

	uploadCmd := fmt.Sprintf(`set -eu
mkdir -p "$HOME/.local/fennec/bin"
chmod 700 "$HOME/.local/fennec/bin"
tmp="$HOME/.local/fennec/bin/.fenbase.upload.$$"
trap 'rm -f "$tmp"' EXIT
gzip -dc > "$tmp"
printf '%%s  %%s\n' '%s' "$tmp" | sha256sum -c - >/dev/null
chmod 700 "$tmp"
mv -f "$tmp" "$HOME/.local/fennec/bin/fenbase"
trap - EXIT
printf '%%s\n' "$HOME/.local/fennec/bin/fenbase"
`, digest)
	installed, err := sshRunOutput(ctx, client, uploadCmd, compressed.Bytes())
	if err != nil {
		return "", fmt.Errorf("upload fenbase binary to cloud computer: %w", err)
	}
	return strings.TrimSpace(string(installed)), nil
}

func findLocalFenbaseBinary(home, arch, explicitPath string) string {
	candidates := []string{}
	if explicitPath != "" {
		candidates = append(candidates, explicitPath)
	}
	if envPath := strings.TrimSpace(os.Getenv("FENBASE_BINARY")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "fenbase-linux-"+arch),
			filepath.Join(dir, "..", "Resources", "fenbase-linux-"+arch),
		)
		if hostruntime.GOOS == "linux" && hostruntime.GOARCH == arch {
			candidates = append(candidates, filepath.Join(dir, "fenbase"))
		}
	}
	if home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "fennec", "bin", "fenbase-linux-"+arch))
		if hostruntime.GOOS == "linux" && hostruntime.GOARCH == arch {
			candidates = append(candidates, filepath.Join(home, ".local", "fennec", "bin", "fenbase"))
		}
	}
	if hostruntime.GOOS == "linux" && hostruntime.GOARCH == arch {
		if found, err := exec.LookPath("fenbase"); err == nil {
			candidates = append(candidates, found)
		}
	}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		if f, err := os.Open(path); err == nil {
			var magic [4]byte
			n, _ := io.ReadFull(f, magic[:])
			f.Close()
			if n == 4 && bytes.Equal(magic[:], []byte{0x7f, 'E', 'L', 'F'}) {
				return path
			}
		}
	}
	return ""
}

func initAndStartRemoteFenbase(ctx context.Context, client *ssh.Client, remoteBin, user, password string) error {
	// Native terminal agents use the same verified core distribution as
	// Fennec. Provision it with the hosted server, not on the first attach.
	if err := setup.ReconcileHerdr(ctx, client); err != nil {
		return fmt.Errorf("prepare Fenbase terminal core: %w", err)
	}
	coreLink := filepath.Join(filepath.Dir(remoteBin), "hc")
	if _, err := sshRunOutput(ctx, client, fmt.Sprintf(`set -eu
if [ ! -e %s ]; then ln -s "$HOME/.local/bin/herdr-core" %s; fi
`, shellQuote(coreLink), shellQuote(coreLink)), nil); err != nil {
		return fmt.Errorf("link Fenbase terminal core: %w", err)
	}
	initCmd := fmt.Sprintf(`set -eu
data="$HOME/.local/fennec/fenbase"
mkdir -p "$data"
chmod 700 "$data"
if [ ! -f "$data/config.json" ]; then
  %s init --data "$data" --user %s
fi
`, shellQuote(remoteBin), shellQuote(user))
	if _, err := sshRunOutput(ctx, client, initCmd, []byte(password+"\n")); err != nil {
		return fmt.Errorf("initialize Fenbase on cloud computer: %w", err)
	}

	startCmd := fmt.Sprintf(`set -eu
data="$HOME/.local/fennec/fenbase"
nohup %s serve --data "$data" --insecure-loopback </dev/null >>"$data/server.log" 2>&1 &
`, shellQuote(remoteBin))
	if _, err := sshRunOutput(ctx, client, startCmd, nil); err != nil {
		return fmt.Errorf("start Fenbase server on cloud computer: %w", err)
	}
	return nil
}

func setupRestrictedFenbaseSSH(ctx context.Context, client *ssh.Client, home, runtimeID string) error {
	sshDir := fenbaselink.FenbaseSSHDir(home)
	if err := os.MkdirAll(sshDir, 0700); err != nil {
		return fmt.Errorf("create fenbase SSH key directory: %w", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(priv, "Fennec restricted fenbase tunnel")
	if err != nil {
		return err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return err
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	keyPath := fenbaselink.FenbaseSSHKeyPath(home, runtimeID)
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0600); err != nil {
		return fmt.Errorf("save restricted fenbase SSH key: %w", err)
	}

	authKeyLine := fmt.Sprintf(
		`restrict,port-forwarding,permitopen="127.0.0.1:%s",permitopen="[::1]:%s" %s`,
		fenbase.DefaultPort, fenbase.DefaultPort, pubLine,
	)
	setupScript := fmt.Sprintf(`set -eu
if ! id -u %s >/dev/null 2>&1; then
  useradd --system --create-home --home-dir /home/%s --shell /usr/sbin/nologin %s
else
  usermod --shell /usr/sbin/nologin %s
fi
# Unlock account for pubkey-only auth under UsePAM no while keeping password login impossible.
usermod -p '*' %s
chown %s:%s /home/%s
chmod 755 /home/%s
mkdir -p /home/%s/.ssh /etc/fenbase /run/sshd
chmod 700 /home/%s/.ssh /etc/fenbase
chmod 755 /run/sshd
cat > /home/%s/.ssh/authorized_keys
chmod 600 /home/%s/.ssh/authorized_keys
chown -R %s:%s /home/%s/.ssh

if [ ! -f /etc/fenbase/ssh_host_ed25519_key ]; then
  ssh-keygen -q -t ed25519 -N '' -f /etc/fenbase/ssh_host_ed25519_key
fi
chmod 600 /etc/fenbase/ssh_host_ed25519_key

cat > /etc/fenbase/sshd_config <<'CFG'
Port %s
ListenAddress 127.0.0.1
HostKey /etc/fenbase/ssh_host_ed25519_key
PidFile /run/fenbase-sshd.pid
AllowUsers %s
PubkeyAuthentication yes
AuthorizedKeysFile /home/%s/.ssh/authorized_keys
PasswordAuthentication no
KbdInteractiveAuthentication no
UsePAM no
AllowTcpForwarding local
PermitOpen 127.0.0.1:%s [::1]:%s
AllowStreamLocalForwarding no
AllowAgentForwarding no
X11Forwarding no
PermitTunnel no
PermitTTY no
PermitUserRC no
PermitUserEnvironment no
ForceCommand /usr/sbin/nologin
CFG
chmod 600 /etc/fenbase/sshd_config

if [ -f /run/fenbase-sshd.pid ]; then
  kill "$(cat /run/fenbase-sshd.pid)" 2>/dev/null || true
  rm -f /run/fenbase-sshd.pid
fi
/usr/sbin/sshd -t -f /etc/fenbase/sshd_config
/usr/sbin/sshd -f /etc/fenbase/sshd_config
cat /etc/fenbase/ssh_host_ed25519_key.pub
`,
		fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser,
		fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser,
		fenbaselink.FenbaseSSHPort,
		fenbase.RestrictedSSHUser, fenbase.RestrictedSSHUser,
		fenbase.DefaultPort, fenbase.DefaultPort,
	)
	hostPubOut, err := sshRunOutput(ctx, client, setupScript, []byte(authKeyLine+"\n"))
	if err != nil {
		return fmt.Errorf("configure restricted fenbase SSH user on cloud computer: %w", err)
	}
	hostPub := strings.TrimSpace(string(hostPubOut))
	if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hostPub)); err != nil {
		return fmt.Errorf("invalid restricted fenbase sshd host key: %w", err)
	}
	knownPath := fenbaselink.FenbaseSSHKnownHostsPath(home, runtimeID)
	if err := os.WriteFile(knownPath, []byte(hostPub+"\n"), 0600); err != nil {
		return fmt.Errorf("save pinned fenbase host key: %w", err)
	}
	return waitForRemoteFenbasePort(ctx, client, net.JoinHostPort("127.0.0.1", fenbaselink.FenbaseSSHPort))
}

func waitForRemoteFenbasePort(ctx context.Context, client *ssh.Client, addr string) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		conn, err := client.DialContext(dialCtx, "tcp", addr)
		cancel()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	tail, _ := sshRunOutput(ctx, client, `tail -n 30 "$HOME/.local/fennec/fenbase/server.log" 2>/dev/null || true`, nil)
	if msg := strings.TrimSpace(string(tail)); msg != "" {
		return fmt.Errorf("Fenbase server did not start listening on %s: %s", addr, msg)
	}
	return fmt.Errorf("Fenbase server did not start listening on %s", addr)
}

func createInitialWorkspace(ctx context.Context, home, mgmtURI, workspace string) error {
	link, err := fenbaselink.New(fenbaselink.Settings{URI: mgmtURI, Home: home, Origin: "runta"})
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	link.Start(callCtx)
	defer link.Close()
	return link.Call(callCtx, "workspace.create", "", map[string]string{"name": workspace}, nil)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// Verify net import is used for type consistency if needed.
var _ = net.JoinHostPort
