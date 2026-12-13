package runta

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/pem"
	"fennec/internal/launchprofile"
	"fennec/internal/sshcarrier"
	"fennec/internal/sshtransport"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Connect provisions a device-specific key and verifies the SSH gateway against
// the host key returned by the authenticated HTTPS API. No host-key bypass.
type SSHConnectionConfig struct {
	Address   string
	Config    *ssh.ClientConfig
	HostKey   ssh.PublicKey
	ClientKey ssh.PublicKey
	NoDelay   bool
}

func (c *Client) PrepareSSH(ctx context.Context, id, directory string) (*SSHConnectionConfig, error) {
	if cached := verifiedSSHCache.get(c.Endpoint, c.Token, id, directory, false, !c.NoSSHNoDelay); cached != nil {
		return cached, nil
	}
	return c.prepareSSH(ctx, id, directory, false)
}

func (c *Client) PrepareOwnedSSH(ctx context.Context, id, directory string) (*SSHConnectionConfig, error) {
	if cached := verifiedSSHCache.get(c.Endpoint, c.Token, id, directory, true, !c.NoSSHNoDelay); cached != nil {
		return cached, nil
	}
	return c.prepareSSH(ctx, id, directory, true)
}

// RefreshOwnedSSH invalidates any cached SSH keys, host key, and ownership
// identity for id and re-fetches them from the Runta API.
func (c *Client) RefreshOwnedSSH(ctx context.Context, id, directory string) (*SSHConnectionConfig, error) {
	c.InvalidateSSHCache(id, directory)
	return c.prepareSSH(ctx, id, directory, true)
}

func (c *Client) prepareSSH(ctx context.Context, id, directory string, owned bool, verified ...func() error) (*SSHConnectionConfig, error) {
	defer launchprofile.Begin("ssh.provision")()
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "runtime_key")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		_, private, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		block, e := ssh.MarshalPrivateKey(private, "Fennec runtime connector")
		if e != nil {
			return nil, e
		}
		data = pem.EncodeToMemory(block)
		file, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		_, e = file.Write(data)
		file.Close()
		if e != nil {
			return nil, e
		}
	} else if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, err
	}
	public := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	type key struct {
		ID     string `json:"id"`
		Public string `json:"public_key"`
	}
	var keys struct {
		Data []key `json:"data"`
	}
	var attached struct {
		Data []key `json:"data"`
	}
	var host struct {
		Data struct {
			Public string `json:"public_key"`
		} `json:"data"`
	}
	type query struct {
		path   string
		output any
	}
	queries := []query{
		{"/v2/ssh-keys", &keys},
		{"/v2/runtimes/" + url.PathEscape(id) + "/ssh-keys", &attached},
		{"/v2/ssh-host-key", &host},
	}
	var identity struct {
		Data struct {
			User string `json:"user_id"`
		} `json:"data"`
	}
	var computer struct {
		Data Runtime `json:"data"`
	}
	if owned {
		queries = append(queries, query{"/v2/me", &identity}, query{"/v2/runtimes/" + url.PathEscape(id), &computer})
	}
	failures := make([]error, len(queries))
	var pending sync.WaitGroup
	for index, query := range queries {
		pending.Add(1)
		go func(index int, path string, output any) {
			defer pending.Done()
			failures[index] = c.request(ctx, "GET", path, nil, "", output)
		}(index, query.path, query.output)
	}
	pending.Wait()
	for _, failure := range failures {
		if failure != nil {
			return nil, failure
		}
	}
	if owned {
		if identity.Data.User == "" || computer.Data.ID != id || computer.Data.Owner != identity.Data.User || !IsFennecRuntime(computer.Data) {
			return nil, fmt.Errorf("cloud computer ownership mismatch")
		}
		if computer.Data.Status != "running" || computer.Data.Degraded {
			return nil, &NotReadyError{Status: computer.Data.Status, Degraded: computer.Data.Degraded}
		}
	}
	// Read-only key discovery may overlap runtime resolution. Never create or
	// attach a key (or publish a host pin) until the resolved owner/runtime agrees.
	for _, verify := range verified {
		if verify != nil {
			if err := verify(); err != nil {
				return nil, err
			}
		}
	}
	keyID := ""
	for _, k := range keys.Data {
		if strings.TrimSpace(k.Public) == public {
			keyID = k.ID
			break
		}
	}
	// A new device key is never attached yet, so the runtime's revision for
	// attaching it is read while the key is created (one round trip, not two).
	var runtime Runtime
	var runtimeErr error
	runtimeRead := make(chan struct{})
	readRuntime := func() { runtime, runtimeErr = c.Get(ctx, id); close(runtimeRead) }
	reading := false
	if keyID == "" {
		reading = true
		go readRuntime()
		var created struct {
			Data key `json:"data"`
		}
		err = c.request(ctx, "POST", "/v2/ssh-keys", map[string]string{"display_name": "Fennec device", "public_key": public}, "", &created)
		if err != nil {
			<-runtimeRead
			return nil, err
		}
		keyID = created.Data.ID
	}
	if keyID == "" {
		return nil, fmt.Errorf("missing SSH key ID")
	}
	found := false
	for _, k := range attached.Data {
		if k.ID == keyID {
			found = true
		}
	}
	if !found {
		if !reading {
			readRuntime()
		}
		<-runtimeRead
		if runtimeErr != nil {
			return nil, runtimeErr
		}
		err = c.request(ctx, "PUT", fmt.Sprintf("/v2/runtimes/%s/ssh-keys/%s?expected_revision=%d", url.PathEscape(id), url.PathEscape(keyID), runtime.Revision), nil, "", nil)
		if err != nil {
			return nil, err
		}
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(host.Data.Public))
	if err != nil {
		return nil, err
	}
	endpoint, _ := url.Parse(c.Endpoint)
	hostname := strings.TrimPrefix(endpoint.Hostname(), "api.")
	address := net.JoinHostPort("ssh."+hostname, "22")
	// Persist only the public gateway key obtained over authenticated HTTPS.
	// OpenSSH diagnostics use this file with StrictHostKeyChecking=yes.
	known := "ssh." + hostname + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostKey))) + "\n"
	if err = os.WriteFile(filepath.Join(directory, "known_hosts"), []byte(known), 0600); err != nil {
		return nil, err
	}
	config := &ssh.ClientConfig{User: id, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(hostKey), Timeout: 20 * time.Second}
	prepared := &SSHConnectionConfig{Address: address, Config: config, HostKey: hostKey, ClientKey: signer.PublicKey(), NoDelay: !c.NoSSHNoDelay}
	verifiedSSHCache.put(c.Endpoint, c.Token, id, directory, prepared, owned)
	return prepared, nil
}

func (c *Client) Connect(ctx context.Context, id, directory string) (*ssh.Client, error) {
	defer launchprofile.Begin("ssh.provision_and_connect")()
	if verified := verifiedSSHCache.get(c.Endpoint, c.Token, id, directory, false, !c.NoSSHNoDelay); verified != nil {
		return connectCachedSSH(ctx, verified, func(ctx context.Context) (*SSHConnectionConfig, error) {
			c.InvalidateSSHCache(id, directory)
			return c.prepareSSH(ctx, id, directory, false)
		}, dialPreparedSSH)
	}
	cached := cachedSSHConfig(c.Endpoint, id, directory)
	if cached != nil {
		cached.NoDelay = !c.NoSSHNoDelay
	}
	return connectPreparedSSH(ctx, cached, func(ctx context.Context) (*SSHConnectionConfig, error) { return c.PrepareSSH(ctx, id, directory) }, dialPreparedSSH)
}

// ConnectOwned reuses cached SSH keys, host key, and ownership identity for the
// daemon's single resident SSH connection, re-fetching from Runta only on cache
// miss or SSH authentication/host-key failure.
func (c *Client) ConnectOwned(ctx context.Context, id, directory string) (*ssh.Client, error) {
	dial := c.retainedSSHDialer(directory)
	if verified := verifiedSSHCache.get(c.Endpoint, c.Token, id, directory, true, !c.NoSSHNoDelay); verified != nil {
		return connectCachedSSH(ctx, verified, func(ctx context.Context) (*SSHConnectionConfig, error) {
			return c.RefreshOwnedSSH(ctx, id, directory)
		}, dial)
	}
	cached := cachedSSHConfig(c.Endpoint, id, directory)
	if cached != nil {
		cached.NoDelay = !c.NoSSHNoDelay
	}
	return connectPreparedSSH(ctx, cached, func(ctx context.Context) (*SSHConnectionConfig, error) {
		return c.PrepareOwnedSSH(ctx, id, directory)
	}, dial)
}

func connectCachedSSH(ctx context.Context, verified *SSHConnectionConfig, refresh func(context.Context) (*SSHConnectionConfig, error), dial func(context.Context, *SSHConnectionConfig) (*ssh.Client, error)) (*ssh.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := dial(ctx, verified)
	if err == nil || !IsSSHAuthError(err) {
		return client, err
	}
	fresh, prepErr := refresh(ctx)
	if prepErr != nil {
		return nil, prepErr
	}
	return dial(ctx, fresh)
}

// ConnectResolved overlaps only a cached, pinned authentication handshake with
// runtime discovery. The hint is not authority: resolve must still succeed and
// agree before the resulting connection is returned. When verifiedSSHCache
// already holds the resolved runtime's SSH material, it is reused without
// querying Runta's SSH key endpoints, refreshing only on SSH auth/host-key
// failure (FEN-1038).
func (c *Client) ConnectResolved(ctx context.Context, hint, directory string, resolve func(context.Context) (string, error)) (*ssh.Client, error) {
	defer launchprofile.Begin("ssh.resolve_and_connect")()
	return c.connectResolvedWithDialer(ctx, hint, directory, resolve, c.retainedSSHDialer(directory))
}

func (c *Client) connectResolvedWithDialer(ctx context.Context, hint, directory string, resolve func(context.Context) (string, error), dial func(context.Context, *SSHConnectionConfig) (*ssh.Client, error)) (*ssh.Client, error) {
	cached := verifiedSSHCache.get(c.Endpoint, c.Token, hint, directory, true, !c.NoSSHNoDelay)
	if cached == nil {
		cached = cachedSSHConfig(c.Endpoint, hint, directory)
		if cached != nil {
			cached.NoDelay = !c.NoSSHNoDelay
		}
	}
	var cacheMu sync.Mutex
	usedCache := false
	resolvedID := ""
	client, err := connectPreparedSSH(ctx, cached, func(ctx context.Context) (*SSHConnectionConfig, error) {
		readHint := ""
		if cached != nil {
			readHint = hint
		}
		prepared, err := resolvePreparedSSH(ctx, readHint, resolve, func(ctx context.Context, id string, verify func() error) (*SSHConnectionConfig, error) {
			if verified := verifiedSSHCache.get(c.Endpoint, c.Token, id, directory, true, !c.NoSSHNoDelay); verified != nil {
				if verify != nil {
					if err := verify(); err != nil {
						return nil, err
					}
				}
				cacheMu.Lock()
				usedCache = true
				resolvedID = id
				cacheMu.Unlock()
				return verified, nil
			}
			cfg, err := c.prepareSSH(ctx, id, directory, false, verify)
			if err == nil {
				cacheMu.Lock()
				usedCache = false
				resolvedID = id
				cacheMu.Unlock()
			}
			return cfg, err
		})
		if err == nil && prepared != nil && prepared.Config != nil && prepared.Config.User != "" {
			verifiedSSHCache.put(c.Endpoint, c.Token, prepared.Config.User, directory, prepared, true)
		}
		return prepared, err
	}, dial)
	if err != nil && IsSSHAuthError(err) {
		cacheMu.Lock()
		retryCached := usedCache && resolvedID != ""
		id := resolvedID
		cacheMu.Unlock()
		if retryCached {
			c.InvalidateSSHCache(id, directory)
			fresh, prepErr := c.prepareSSH(ctx, id, directory, false)
			if prepErr != nil {
				return nil, prepErr
			}
			verifiedSSHCache.put(c.Endpoint, c.Token, id, directory, fresh, true)
			return dial(ctx, fresh)
		}
	}
	return client, err
}

// Initial preparation and network recovery must use the same retention policy.
// Otherwise recovery silently moves SSH into the daemon and the worker expires,
// leaving the next application restart unable to retain the upstream transport.
func (c *Client) retainedSSHDialer(directory string) func(context.Context, *SSHConnectionConfig) (*ssh.Client, error) {
	if c.RetainSSHHome != "" {
		return func(ctx context.Context, prepared *SSHConnectionConfig) (*ssh.Client, error) {
			defer launchprofile.Begin("ssh.carrier_lease")()
			// Only a digest scopes the worker to this authenticated account/token.
			// Fresh API validation below still gates all remote commands.
			scope := sha256.Sum256([]byte(c.Endpoint + "\x00" + c.Token))
			return sshcarrier.Dial(ctx, c.RetainSSHHome, sshcarrier.Config{
				Address: prepared.Address, User: prepared.Config.User,
				HostKey: prepared.HostKey.Marshal(), ClientKey: prepared.ClientKey.Marshal(),
				KeyPath: filepath.Join(directory, "runtime_key"), Scope: fmt.Sprintf("%x", scope), NoDelay: prepared.NoDelay,
				Transport:  sshtransport.Mode(),
				ProxyScope: sshtransport.ProxyScope(prepared.Address),
			})
		}
	}
	return dialPreparedSSH
}

func dialPreparedSSH(ctx context.Context, prepared *SSHConnectionConfig) (*ssh.Client, error) {
	defer launchprofile.Begin("ssh.handshake")()
	return sshtransport.Dial(ctx, prepared.Address, sshtransport.Mode(), prepared.Config, prepared.NoDelay)
}
