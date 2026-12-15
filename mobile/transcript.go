package fennecmobile

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strconv"
	"strings"

	"fennec/internal/chatlog"
)

// The chat view reads the agent's own session log; Herdr only supplies the
// live state. internal/chatlog finds and reads the log.
//
// The cloud computer's `fennec-terminal transcript` does the whole read in
// one round trip and sends parsed items (THI-201). A cloud computer whose
// fennec-terminal predates it is read step by step from here, as before.

// oldTerminal is the error an older fennec-terminal gives for a command it
// doesn't know with these arguments.
const oldTerminal = "expected launch or attach"

func (s *Sessions) exec(command string) ([]byte, error) {
	output, _, err := s.run(func(string) (string, error) { return command, nil })
	return output, err
}

// read runs a command that only reads, so it may repeat after a dropped link.
func (s *Sessions) read(command string) ([]byte, error) {
	output, _, err := s.runRead(func(string) (string, error) { return command, nil })
	return output, err
}

// readBulk runs a large read on its own SSH channel rather than the paced
// resident stream (like board.go's requestList), so long initial transcripts
// transfer at full link speed without truncating history.
func (s *Sessions) readBulk(command string) ([]byte, error) {
	output, _, err := s.runReadOn(func(string) (string, error) { return command, nil }, true)
	return output, err
}

// stepwise is the reader for a cloud computer without `fennec-terminal transcript`.
func (s *Sessions) stepwise() *chatlog.Reader {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.log == nil {
		s.log = &chatlog.Reader{Run: s.read}
	}
	return s.log
}

// Transcript returns {"items":[...],"offset":n,"reset":bool,"path":...}.
// Pass offset -1 for the latest part of the log, then the returned offset to
// get only new lines. reset means start over: drop what was shown.
func (s *Sessions) Transcript(address, sessionID string, offset int64) (out0 string, err error) {
	defer func() { err = classify(err) }()
	if !addressPattern.MatchString(address) || !sessionPattern.MatchString(sessionID) {
		return "", errors.New("invalid terminal")
	}
	s.mu.Lock()
	old := s.oldTerminal
	plain := s.plainTranscript
	s.mu.Unlock()
	if !old {
		cmd := `"$HOME/.local/fennec/bin/fennec-terminal" transcript ` + address + " " + sessionID + " " + strconv.FormatInt(offset, 10) + " --lazy-images"
		run := s.read
		if offset < 0 {
			run = s.readBulk
		}
		var raw []byte
		if !plain {
			raw, err = run(transcriptCompressedCommand(cmd))
			if err == nil {
				decoded, gzErr := gunzipBytes(raw)
				if gzErr != nil {
					return "", gzErr
				}
				return strings.TrimSpace(string(decoded)), nil
			}
			if isCompressionUnavailable(err) {
				s.mu.Lock()
				s.plainTranscript = true
				s.mu.Unlock()
				plain = true
			}
		}
		if plain {
			raw, err = run("exec " + cmd)
			if err == nil {
				return strings.TrimSpace(string(raw)), nil
			}
		}
		if !strings.Contains(err.Error(), oldTerminal) {
			return "", err
		}
		s.mu.Lock()
		s.oldTerminal = true
		s.mu.Unlock()
	}
	return s.stepwise().Read(address, sessionID, offset)
}

func transcriptCompressedCommand(cmd string) string {
	return `bash -o pipefail -c '` + cmd + ` | gzip -c'`
}

func gunzipBytes(raw []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func isCompressionUnavailable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "gzip") && !strings.Contains(msg, "bash") {
		return false
	}
	return strings.Contains(msg, "not found") || strings.Contains(msg, "no such file or directory")
}

// TranscriptImage returns the data: URL behind an image reference that
// Transcript sent in place of the image (internal/chatlog ImageRef). The
// chat asks for each image only when it shows it.
func (s *Sessions) TranscriptImage(ref string) (out0 string, err error) {
	defer func() { err = classify(err) }()
	if _, _, _, err := chatlog.ParseImageRef(ref); err != nil {
		return "", err
	}
	raw, err := s.read(`exec "$HOME/.local/fennec/bin/fennec-terminal" transcript-image ` + chatlog.ShellQuote(ref))
	return strings.TrimSpace(string(raw)), err
}
