package localssh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fennec/internal/connectivity"
	"fennec/internal/launchprofile"
	"fennec/internal/runta"
	"golang.org/x/crypto/ssh"
)

// relayRepairCooldown limits how often Link may send Repair=true on
// consecutive reachability failures, preventing rapid forced-repair storms
// while a link is recovering (FEN-1142). A variable for tests.
var relayRepairCooldown = 2 * time.Minute

type LinkConfig struct {
	repair       bool
	lastRepairAt *time.Time
	onlineBatch  *onlineBatch
	Health       func(context.Context, LinkHealth) error `json:"-"`
	Notify       func(context.Context, LinkHealth)       `json:"-"`
	RuntimeID    string                                  `json:"runtime_id"`
	LocalAddress string                                  `json:"local_address"`
	Name         string                                  `json:"name"`
	Directory    string                                  `json:"-"`
	Network      *connectivity.Monitor                   `json:"-"`
	// Only the account-scoped daemon may supply a previously verified owner
	// and borrow its connection. Neither can be supplied by serialized input.
	VerifiedOwner string                                     `json:"-"`
	SharedSSH     func(context.Context) (*ssh.Client, error) `json:"-"`
	// VerifyShared, when set, confirms with one round trip that the borrowed
	// connection still answers, and retires it when it does not. Link calls it
	// on reconnect rounds only: the link has just failed, and a connection that
	// died without closing otherwise passes the borrow at once and then holds
	// the relay bootstrap until its own heartbeat gives up (FEN-1291).
	VerifyShared func(context.Context) error                                       `json:"-"`
	Bootstrap    func(context.Context, LinkBootstrap) (LinkBootstrapResult, error) `json:"-"`
	RelayDial    func(context.Context, string, int) (net.Conn, error)              `json:"-"`
	RelayFailure func(string, error)                                               `json:"-"`
	Drain        *RelayDrain                                                       `json:"-"`
	// Metrics counts verified links and their drops for telemetry (FEN-1111).
	Metrics *RelayLinkMetrics `json:"-"`
	// Pause, when set, holds reconnects while the runtime is known to be
	// paused or stopped and releases them the moment it resumes (FEN-1367).
	// Nil, or a state nobody has read lately, keeps the ordinary backoff.
	Pause *RuntimePause `json:"-"`
}

// Link maintains one reverse connector. Runtime ID must already be provisioned;
// reconnect never creates a runtime or repeats a local command.
func Link(ctx context.Context, api *runta.Client, config LinkConfig, emit func(string, string)) error {
	host, _, err := net.SplitHostPort(config.LocalAddress)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("invalid local endpoint")
	}
	if config.RuntimeID == "" {
		return fmt.Errorf("runtime ID required")
	}
	if err = os.MkdirAll(config.Directory, 0700); err != nil {
		return err
	}
	if config.Network != nil {
		if err = config.Network.WaitOnline(ctx); err != nil {
			return nil
		}
	}
	user := config.VerifiedOwner
	if config.SharedSSH != nil {
		if user == "" {
			return fmt.Errorf("verified connection owner required")
		}
	} else {
		user, err = api.CurrentUser(ctx)
		if err != nil {
			return err
		}
		runtime, err := api.Get(ctx, config.RuntimeID)
		if err != nil {
			return err
		}
		if runtime.Owner != user || !runta.IsFennecRuntime(runtime) {
			return fmt.Errorf("runtime is not owned by the authenticated Fennec user")
		}
	}
	if err = bindLocalOwner(config.Directory, user); err != nil {
		return err
	}
	path := filepath.Join(config.Directory, "device_id")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		raw := make([]byte, 16)
		if _, err = rand.Read(raw); err != nil {
			return err
		}
		data = []byte(hex.EncodeToString(raw))
		if err = os.WriteFile(path, data, 0600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	device := strings.TrimSpace(string(data))
	alias, err := DeviceAlias(config.Name, device)
	if err != nil {
		return err
	}
	hostData, err := os.ReadFile(filepath.Join(config.Directory, "host_key"))
	if err != nil {
		return err
	}
	signer, err := ssh.ParsePrivateKey(hostData)
	if err != nil {
		return err
	}
	hostKey := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	batch := loadOnlineBatch(config.Directory)
	config.onlineBatch = &batch
	var lastRepairAt time.Time
	config.lastRepairAt = &lastRepairAt
	delay := time.Second
	for ctx.Err() == nil {
		if config.Network != nil && !config.Network.Online() {
			emit("offline", alias)
			if waitOnlineWithHealthSamples(ctx, config, device) != nil {
				return nil
			}
			delay = time.Second
		}
		emit("connecting", alias)
		connected := false
		report := func(stage, detail string) {
			if stage == "connected" {
				connected = true
			}
			emit(stage, detail)
		}
		err = linkOnce(ctx, api, config, device, alias, hostKey, user, report)
		if connected && ctx.Err() == nil {
			config.Metrics.Ended(err)
		}
		batch.disconnected(time.Now())
		if saveErr := saveOnlineBatch(config.Directory, batch); saveErr != nil {
			return saveErr
		}
		config.repair = errors.Is(err, errMacUnreachable) && (lastRepairAt.IsZero() || time.Since(lastRepairAt) >= relayRepairCooldown)
		if connected {
			delay = time.Second
		}
		if ctx.Err() != nil {
			return nil
		}
		if config.Network != nil && !config.Network.Refresh() {
			emit("offline", alias)
			if waitOnlineWithHealthSamples(ctx, config, device) != nil {
				return nil
			}
			delay = time.Second
			continue
		}
		var netChanged <-chan struct{}
		if config.Network != nil {
			netChanged = config.Network.Changes()
		}
		emit("reconnecting", err.Error())
		if paused, _ := config.Pause.State(); paused {
			// Nothing can connect until the runtime resumes: wait for that
			// instead of failing a round every few seconds, then reconnect
			// at once with the backoff back at its start.
			config.Metrics.WaitingPaused()
			if !waitRuntimeResumed(ctx, config.Pause, config.Network) {
				return nil
			}
			delay = time.Second
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-netChanged:
			timer.Stop()
			if config.Network != nil && config.Network.Online() {
				delay = time.Second
			}
			continue
		case <-timer.C:
		}
		if delay < 5*time.Second {
			delay *= 2
			if delay > 5*time.Second {
				delay = 5 * time.Second
			}
		}
	}
	return nil
}
func linkOnce(ctx context.Context, api *runta.Client, config LinkConfig, device, alias, hostKey, user string, emit func(string, string)) error {
	round := config.Metrics.StartRound()
	defer round.End()
	setupDone := launchprofile.Begin("connector.setup")
	setupCtx, cancelSetup := context.WithTimeout(ctx, 90*time.Second)
	defer cancelSetup()
	if config.Network != nil {
		changed := config.Network.Changes()
		go func() {
			select {
			case <-changed:
				cancelSetup()
			case <-setupCtx.Done():
			}
		}()
	}
	connectDone := launchprofile.Begin("connector.connect")
	sshStart := time.Now()
	var client *ssh.Client
	var err error
	if config.SharedSSH != nil {
		client, err = config.SharedSSH(setupCtx)
	} else {
		client, err = api.Connect(setupCtx, config.RuntimeID, filepath.Join(config.Directory, "cloud"))
	}
	connectDone()
	if err != nil {
		round.RecordStep(RelayStepSSH, time.Since(sshStart), err)
		return err
	}
	if client == nil {
		err = fmt.Errorf("shared cloud connection unavailable")
		round.RecordStep(RelayStepSSH, time.Since(sshStart), err)
		return err
	}
	if round != nil && config.SharedSSH != nil && config.VerifyShared != nil {
		if err = config.VerifyShared(setupCtx); err != nil {
			round.RecordStep(RelayStepSSH, time.Since(sshStart), err)
			return err
		}
	}
	lease := newLinkSSHLease(ctx, setupCtx, client, config.SharedSSH == nil)
	defer lease.close()
	if err := setupCtx.Err(); err != nil {
		round.RecordStep(RelayStepSSH, time.Since(sshStart), err)
		return err
	}
	round.RecordStep(RelayStepSSH, time.Since(sshStart), nil)
	var bridgePort, agentPort int
	prepared := false
	if config.Bootstrap != nil {
		if config.repair && config.lastRepairAt != nil {
			*config.lastRepairAt = time.Now()
		}
		masterStart := time.Now()
		phase := launchprofile.Begin("connector.resident")
		result, prepareErr := config.Bootstrap(setupCtx, LinkBootstrap{Device: device, Alias: alias, HostKey: hostKey, Repair: config.repair, RelayRevision: relayRevision})
		phase()
		if prepareErr != nil {
			round.RecordStep(RelayStepMaster, time.Since(masterStart), prepareErr)
			return prepareErr
		}
		if result.Ready == result.NeedsSetup {
			err := fmt.Errorf("connector outcome was not confirmed")
			round.RecordStep(RelayStepMaster, time.Since(masterStart), err)
			return err
		}
		if result.Ready {
			if result.BridgePort < 1 || result.BridgePort > 65535 || result.AgentPort < 1 || result.AgentPort > 65535 {
				err := fmt.Errorf("invalid relay ports")
				round.RecordStep(RelayStepMaster, time.Since(masterStart), err)
				return err
			}
			key, _, options, rest, keyErr := ssh.ParseAuthorizedKey([]byte(result.PublicKey))
			if keyErr != nil || len(options) != 0 || len(strings.TrimSpace(string(rest))) != 0 || key.Type() != ssh.KeyAlgoED25519 {
				err := fmt.Errorf("invalid pairing public key")
				round.RecordStep(RelayStepMaster, time.Since(masterStart), err)
				return err
			}
			if err := addPairingKey(setupCtx, config.Directory, key, user); err != nil {
				round.RecordStep(RelayStepMaster, time.Since(masterStart), err)
				return err
			}
			bridgePort, agentPort, prepared = result.BridgePort, result.AgentPort, true
		}
		round.RecordStep(RelayStepMaster, time.Since(masterStart), nil)
	}
	tunnelStart := time.Now()
	if !prepared {
		emit("pairing", alias)
		phase := launchprofile.Begin("connector.pair")
		err = PairRuntime(setupCtx, client, config.Directory, device, user)
		phase()
		if err != nil {
			round.RecordTunnelOnce(time.Since(tunnelStart), err)
			return err
		}
		emit("opening_tunnel", alias)
		phase = launchprofile.Begin("connector.relay")
		bridgePort, agentPort, err = StartRelay(setupCtx, client, device)
		phase()
		if err != nil {
			round.RecordTunnelOnce(time.Since(tunnelStart), err)
			return err
		}
		emit("configuring_alias", alias)
		phase = launchprofile.Begin("connector.alias")
		err = InstallAlias(setupCtx, client, alias, fmt.Sprintf("127.0.0.1:%d", agentPort), device, hostKey, true)
		phase()
		if err != nil {
			round.RecordTunnelOnce(time.Since(tunnelStart), err)
			return err
		}
	}
	if !lease.finishSetup() || setupCtx.Err() != nil {
		err := fmt.Errorf("connector setup deadline exceeded")
		round.RecordTunnelOnce(time.Since(tunnelStart), err)
		return err
	}
	cancelSetup()
	setupDone()
	if config.RelayDial == nil {
		round.RecordTunnelOnce(time.Since(tunnelStart), nil)
	}
	if config.Health == nil {
		emit("connected", alias)
	}
	// Standalone connectors own their connection and health checks. A daemon
	// connector relies on the shared resident health/recovery loop instead.
	keepaliveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Offline transitions invalidate this relay's idle bridges even when the
	// daemon retains SSH for a fast terminal resume. Online routing notifications
	// alone must not repeatedly tear down a healthy reverse link.
	if config.SharedSSH != nil && config.Network != nil {
		go cancelOfflineRelay(keepaliveCtx, config.Network, cancel)
	}
	if config.SharedSSH == nil {
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				var changed <-chan struct{}
				if config.Network != nil {
					changed = config.Network.Changes()
					if !config.Network.Online() {
						client.Close()
						return
					}
				}
				select {
				case <-keepaliveCtx.Done():
					return
				case <-ticker.C:
				case <-changed:
				}
				reply := make(chan error, 1)
				go func() { _, _, e := client.SendRequest("keepalive@openssh.com", true, nil); reply <- e }()
				timeout := time.NewTimer(3 * time.Second)
				select {
				case e := <-reply:
					timeout.Stop()
					if e != nil {
						client.Close()
						return
					}
				case <-timeout.C:
					client.Close()
					return
				case <-keepaliveCtx.Done():
					timeout.Stop()
					return
				}
			}
		}()
	}
	var healthResult chan error
	if config.Health != nil {
		healthResult = make(chan error, 1)
		monitorCtx, cancelMonitor := context.WithCancel(keepaliveCtx)
		if config.Drain != nil {
			go func() {
				select {
				case <-config.Drain.Channel():
					cancelMonitor()
				case <-monitorCtx.Done():
				}
			}()
		}
		go func() {
			defer cancelMonitor()
			healthResult <- monitorLinkWithRound(monitorCtx, config, device, alias, emit, round)
			if config.Drain == nil || !config.Drain.Draining() {
				cancel()
			}
		}()
	}
	var tunnelMu sync.Mutex
	var lastDialErr error
	if config.RelayDial != nil {
		err = serveResidentRelayWithDrain(keepaliveCtx, func(ctx context.Context) (net.Conn, error) {
			conn, dialErr := config.RelayDial(ctx, device, bridgePort)
			if dialErr == nil {
				round.RecordTunnelOnce(time.Since(tunnelStart), nil)
			} else {
				tunnelMu.Lock()
				lastDialErr = dialErr
				tunnelMu.Unlock()
			}
			return conn, dialErr
		}, config.LocalAddress, config.Drain, config.RelayFailure)
	} else {
		err = serveRelay(keepaliveCtx, client, bridgePort, config.LocalAddress, config.SharedSSH == nil)
	}
	var healthErr error
	if healthResult != nil {
		cancel()
		healthErr = <-healthResult
	}
	if config.RelayDial != nil {
		tunnelMu.Lock()
		tunnelErr := lastDialErr
		tunnelMu.Unlock()
		if tunnelErr == nil {
			tunnelErr = healthErr
		}
		if tunnelErr == nil {
			tunnelErr = err
		}
		if tunnelErr == nil {
			tunnelErr = fmt.Errorf("reverse tunnel closed")
		}
		round.RecordTunnelOnce(time.Since(tunnelStart), tunnelErr)
	}
	if healthErr != nil {
		return healthErr
	}
	if err == nil {
		return fmt.Errorf("reverse tunnel closed")
	}
	return err
}
