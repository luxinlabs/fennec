package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

type Client struct{ Socket string }

func (client Client) Call(ctx context.Context, method string, params any, result any) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	payload, err := json.Marshal(params)
	if err != nil {
		return err
	}
	request := Request{Version: Version, ID: hex.EncodeToString(nonce[:]), Method: method, Params: payload}
	deadline := time.Time{}
	delay := RestartPollDelay
	restarting := false
	for {
		err := client.callOnce(ctx, request, result)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil && !isFault(err) {
			return ctx.Err()
		}
		if ctx.Err() != nil || method == "daemon.ping" || method == "daemon.drain" {
			return err
		}
		retry := client.shouldWaitForRestart(err)
		// Once this call has been told the daemon is restarting, a connection
		// dropped while the restart marker stands is the old daemon closing:
		// it rejects every request before running it while it drains, so
		// waiting can't run the command twice (FEN-828).
		if !retry && restarting && !isFault(err) && IsRestarting(client.Socket) {
			retry = true
		}
		if !retry {
			return err
		}
		restarting = true
		if deadline.IsZero() {
			deadline = time.Now().Add(RestartWaitLimit)
		}
		if !time.Now().Before(deadline) {
			return err
		}
		wait := min(delay, time.Until(deadline))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay = min(2*delay, 500*time.Millisecond)
	}
}

func isFault(err error) bool {
	var fault *Fault
	return errors.As(err, &fault)
}

func (client Client) shouldWaitForRestart(err error) bool {
	var fault *Fault
	if !errors.As(err, &fault) {
		return false
	}
	if fault.Code == CodeDaemonRestarting {
		return true
	}
	return fault.Code == "daemon_unavailable" && IsRestarting(client.Socket)
}

func (client Client) callOnce(ctx context.Context, request Request, result any) error {
	connection, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", client.Socket)
	if err != nil {
		return &Fault{Code: "daemon_unavailable", Message: "Fennec daemon is not running", Retryable: true}
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { connection.Close() })
	defer stop()
	if err := json.NewEncoder(connection).Encode(request); err != nil {
		return err
	}
	var response Response
	if err := json.NewDecoder(io.LimitReader(connection, 8<<20)).Decode(&response); err != nil {
		return err
	}
	if response.Version != Version || response.ID != request.ID {
		return fmt.Errorf("control response identity mismatch")
	}
	if response.Error != nil {
		return response.Error
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(response.Result, result)
}
