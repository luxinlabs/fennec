package launcher

import (
	"bytes"
	"encoding/json"
	"fennec/internal/agentcmd"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type entryRecord = agentcmd.EntryRecord

// MovedName is where a regular-file entry's original stays while wrapped.
func MovedName(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".fennec-original")
}

var errManagedLauncher = agentcmd.ErrManagedLauncher

// InstallEntry replaces only an executable symlink. Its target stays in place.
// The sidecar is written exclusively before replacement, enabling recovery.
func InstallEntry(path, daemon, agent string) error {
	return withEntryLock(path, func() error { return installEntry(path, daemon, agent) })
}
func installEntry(path, daemon, agent string) error {
	if !Supported[agent] || !filepath.IsAbs(path) || !filepath.IsAbs(daemon) {
		return fmt.Errorf("invalid entry installation")
	}
	if data, err := os.ReadFile(path + ".fennec-original.json"); err == nil {
		var old entryRecord
		if json.Unmarshal(data, &old) != nil {
			return fmt.Errorf("invalid entry backup")
		}
		current, _ := os.ReadFile(path)
		if old.PendingWrapper != "" && bytes.Equal(current, []byte(old.PendingWrapper)) {
			old.Wrapper = old.PendingWrapper
			old.PendingWrapper = ""
			if err := writeEntryRecord(path, old); err != nil {
				return err
			}
		}
		if !old.Moved && (bytes.Equal(current, []byte(old.Wrapper)) || old.PendingWrapper != "" && bytes.Equal(current, []byte(old.PendingWrapper))) {
			if _, _, _, store := versionStore(old.Target); store {
				// Wrapped by an earlier Fennec: hand the entry back to the
				// agent's updater, at its newest installed version.
				if err := restoreEntry(path); err != nil {
					return err
				}
				return ErrSelfUpdatingEntry
			}
		}
		if bytes.Equal(current, []byte(old.Wrapper)) {
			if old.Wrapper != entryScript(daemon, agent, old.Target) {
				return fmt.Errorf("entry points to a different daemon; restore before reinstalling")
			}
			return nil
		}
		if old.Moved {
			// The agent's updater wrote a new binary over the wrapper: the kept
			// copy is the old version. Drop it and wrap the new one.
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && !bytes.Contains(current[:min(len(current), 128)], []byte("# Fennec managed")) {
				if err := os.Remove(old.Target); err != nil && !os.IsNotExist(err) {
					return err
				}
				if err := os.Remove(path + ".fennec-original.json"); err != nil {
					return err
				}
				return installMovedEntry(path, daemon, agent)
			}
			return fmt.Errorf("entry changed since installation; reconcile before replacing")
		}
		link, linkErr := os.Readlink(path)
		target, targetErr := filepath.EvalSymlinks(path)
		if linkErr == nil && targetErr == nil && link == old.Link && target == old.Target {
			return publishEntry(path, old.Link, old.Wrapper)
		}
		return fmt.Errorf("entry changed since installation; reconcile before replacing")
	} else if !os.IsNotExist(err) {
		return err
	}
	link, err := os.Readlink(path)
	if err != nil {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			return installMovedEntry(path, daemon, agent)
		}
		return fmt.Errorf("entry must be a symlink or an executable: %w", err)
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if _, _, _, store := versionStore(target); store {
		return ErrSelfUpdatingEntry
	}
	for _, p := range []string{target, daemon} {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return fmt.Errorf("entry executable unavailable")
		}
	}
	script := entryScript(daemon, agent, target)
	record, _ := json.Marshal(entryRecord{Link: link, Target: target, Wrapper: script})
	backup, err := os.OpenFile(path+".fennec-original.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = backup.Write(record)
	if err == nil {
		err = backup.Sync()
	}
	closeErr := backup.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return publishEntry(path, link, script)
}

func publishEntry(path, link, script string) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".fennec-entry-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(script)
	if err == nil {
		err = temp.Chmod(0755)
	}
	temp.Close()
	if err != nil {
		return err
	}
	current, err := os.Readlink(path)
	if err != nil || current != link {
		return fmt.Errorf("entry changed during installation")
	}
	return os.Rename(temp.Name(), path)
}

func RestoreEntry(path string) error {
	return withEntryLock(path, func() error { return restoreEntry(path) })
}
func restoreEntry(path string) error {
	data, err := os.ReadFile(path + ".fennec-original.json")
	if err != nil {
		return err
	}
	var record entryRecord
	if json.Unmarshal(data, &record) != nil || (record.Link == "" && !record.Moved) {
		return fmt.Errorf("invalid entry backup")
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, []byte(record.Wrapper)) && (record.PendingWrapper == "" || !bytes.Equal(current, []byte(record.PendingWrapper))) {
		return fmt.Errorf("entry was changed by another installer; preserved")
	}
	if record.Moved {
		if record.Target != MovedName(path) {
			return fmt.Errorf("invalid entry backup")
		}
		if err = os.Rename(record.Target, path); err != nil {
			return err
		}
		return os.Remove(path + ".fennec-original.json")
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".fennec-restore-")
	if err != nil {
		return err
	}
	name := temp.Name()
	temp.Close()
	os.Remove(name)
	defer os.Remove(name)
	if err = os.Symlink(currentLink(record.Link, record.Target), name); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	return os.Remove(path + ".fennec-original.json")
}

// installMovedEntry wraps a regular executable. The sidecar is written first;
// the original is hard-linked beside the entry, then the wrapper replaces the
// entry atomically, so the command is never missing. An updater that writes
// through its own executable path updates the kept copy, which the wrapper
// runs; one that writes the entry path replaces the wrapper, and the next
// reconcile wraps the new binary.
func installMovedEntry(path, daemon, agent string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if bytes.Contains(data[:min(len(data), 128)], []byte("# Fennec managed")) {
		return fmt.Errorf("entry is a Fennec launcher without its record")
	}
	for _, p := range []string{daemon} {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return fmt.Errorf("entry executable unavailable")
		}
	}
	kept := MovedName(path)
	if _, err := os.Lstat(kept); err == nil {
		return fmt.Errorf("%s exists without a Fennec record; preserved", kept)
	}
	original, err := os.Stat(path)
	if err != nil {
		return err
	}
	script := entryScript(daemon, agent, kept)
	record, _ := json.Marshal(entryRecord{Target: kept, Wrapper: script, Moved: true})
	backup, err := os.OpenFile(path+".fennec-original.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = backup.Write(record)
	if err == nil {
		err = backup.Sync()
	}
	if closeErr := backup.Close(); err == nil {
		err = closeErr
	}
	undo := func() { os.Remove(kept); os.Remove(path + ".fennec-original.json") }
	if err != nil {
		undo()
		return err
	}
	if err = os.Link(path, kept); err != nil {
		undo()
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".fennec-entry-")
	if err != nil {
		undo()
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(script)
	if err == nil {
		err = temp.Chmod(0755)
	}
	temp.Close()
	if err == nil {
		if now, statErr := os.Stat(path); statErr != nil || !os.SameFile(now, original) {
			err = fmt.Errorf("entry changed during installation")
		}
	}
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		undo()
		return err
	}
	return nil
}

// OriginalEntry resolves only an intact managed wrapper, without executing it.
func OriginalEntry(path string) (string, error) {
	return agentcmd.OriginalEntry(path)
}

func entryScript(daemon, agent, target string) string {
	quote := func(s string) string {
		return "'" + string(bytes.ReplaceAll([]byte(s), []byte("'"), []byte("'\"'\"'"))) + "'"
	}
	return "#!/bin/sh\n# Fennec managed entry v1\n" + passthroughFallback(target) + removedApplicationFallback(daemon, target, agentcmd.BinaryName(agent)) + "exec " + quote(daemon) + " dispatch-entry " + quote(agent) + " " + quote(target) + " \"$@\"\n"
}

// A missing application is different from a failed cloud launch. Only when the
// installed executable no longer exists may a stale wrapper run the original
// agent. Announce the location change rather than silently doing cloud work locally.
func removedApplicationFallback(daemon, target, binaryName string) string {
	return removedPathFallback(daemon, target, "", binaryName, true)
}

func withEntryLock(path string, operation func() error) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("absolute entry required")
	}
	lock, err := os.OpenFile(path+".fennec-lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return operation()
}
func writeEntryRecord(path string, record entryRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".fennec-backup-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path+".fennec-original.json")
}

// ReconcileEntry upgrades only an intact Fennec-owned wrapper. An external
// installer or user edit is preserved. The pending record makes interrupted
// upgrades readable and restorable on either side of the atomic rename.
func ReconcileEntry(path, daemon, agent string) error {
	return withEntryLock(path, func() error {
		installErr := installEntry(path, daemon, agent)
		if installErr == nil {
			return nil
		}
		if _, err := os.Lstat(path + ".fennec-original.json"); os.IsNotExist(err) {
			// Nothing to upgrade: the install's own reason is the answer.
			return installErr
		}
		if !Supported[agent] || !filepath.IsAbs(daemon) {
			return fmt.Errorf("invalid entry reconciliation")
		}
		if info, err := os.Stat(daemon); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return fmt.Errorf("current executable unavailable")
		}
		if _, err := OriginalEntry(path); err != nil {
			return err
		}
		data, err := os.ReadFile(path + ".fennec-original.json")
		if err != nil {
			return err
		}
		var record entryRecord
		if len(data) > 65536 || json.Unmarshal(data, &record) != nil || (record.Link == "" && !record.Moved) {
			return fmt.Errorf("invalid managed backup")
		}
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, []byte(record.Wrapper)) && (record.PendingWrapper == "" || !bytes.Equal(current, []byte(record.PendingWrapper))) {
			return fmt.Errorf("external entry modification preserved")
		}
		desired := entryScript(daemon, agent, record.Target)
		if bytes.Equal(current, []byte(desired)) {
			record.Wrapper = desired
			record.PendingWrapper = ""
			return writeEntryRecord(path, record)
		}
		record.PendingWrapper = desired
		if err := writeEntryRecord(path, record); err != nil {
			return err
		}
		file, err := os.CreateTemp(filepath.Dir(path), ".fennec-entry-")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		if _, err = file.WriteString(desired); err != nil {
			file.Close()
			return err
		}
		if err = file.Chmod(0755); err != nil {
			file.Close()
			return err
		}
		if err = file.Sync(); err != nil {
			file.Close()
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}
		latest, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(latest, current) {
			return fmt.Errorf("entry changed during repair; preserved")
		}
		if err = os.Rename(file.Name(), path); err != nil {
			return err
		}
		record.Wrapper = desired
		record.PendingWrapper = ""
		return writeEntryRecord(path, record)
	})
}
