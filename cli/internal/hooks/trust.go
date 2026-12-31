package hooks

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

// TrustedHook represents one hook returned by an agent's app server.
type TrustedHook struct {
	Key     string
	Command string
	Source  string
	Hash    string
	Status  string
}

func (h TrustedHook) Trusted() bool { return h.Status == "trusted" }

// HookTrustError reports a failure communicating with an agent's trust server.
type HookTrustError struct {
	Message string
}

func (e *HookTrustError) Error() string { return e.Message }

type rpcResponse struct {
	result map[string]any
	err    error
}

type appServer struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stderr    bytes.Buffer
	stderrMu  sync.Mutex
	mu        sync.Mutex
	writeMu   sync.Mutex
	nextID    int
	pending   map[int]chan rpcResponse
	codexHome string
	done      chan struct{}
}

func trustEnv(local cliutil.Local, hooksFile string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "CODEX_HOME=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "HOME="+local.Home, "CODEX_HOME="+filepath.Dir(hooksFile))
	return out
}

func startAppServer(command []string, env []string) (*appServer, error) {
	if len(command) == 0 {
		return nil, &HookTrustError{Message: "empty hook_trust command"}
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, &HookTrustError{Message: fmt.Sprintf("%s: %v", strings.Join(command, " "), err)}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, &HookTrustError{Message: fmt.Sprintf("%s: %v", strings.Join(command, " "), err)}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, &HookTrustError{Message: fmt.Sprintf("%s: %v", strings.Join(command, " "), err)}
	}
	if err := cmd.Start(); err != nil {
		return nil, &HookTrustError{Message: fmt.Sprintf("%s: %v", strings.Join(command, " "), err)}
	}
	s := &appServer{
		cmd:     cmd,
		stdin:   stdin,
		nextID:  1,
		pending: map[int]chan rpcResponse{},
		done:    make(chan struct{}),
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := stderr.Read(buf)
			if n > 0 {
				s.stderrMu.Lock()
				s.stderr.Write(buf[:n])
				s.stderrMu.Unlock()
			}
			if rerr != nil {
				return
			}
		}
	}()
	go s.readLoop(stdout)

	hello, err := s.call("initialize", map[string]any{
		"clientInfo": map[string]any{"name": "fluttairbar", "version": "1"},
	}, 60*time.Second)
	if err != nil {
		_ = s.close()
		return nil, err
	}
	if ch, ok := hello["codexHome"].(string); ok {
		s.codexHome = ch
	}
	_ = s.send(map[string]any{"method": "initialized"})
	return s, nil
}

func (s *appServer) readLoop(r io.Reader) {
	defer func() {
		s.stderrMu.Lock()
		errText := strings.TrimSpace(s.stderr.String())
		s.stderrMu.Unlock()
		msg := "the app server ended"
		if errText != "" {
			msg += ": " + errText
		}
		s.mu.Lock()
		for id, ch := range s.pending {
			ch <- rpcResponse{err: &HookTrustError{Message: msg}}
			delete(s.pending, id)
		}
		s.mu.Unlock()
		close(s.done)
	}()

	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			s.handleLine(bytes.TrimSpace(line))
		}
		if err != nil {
			return
		}
	}
}

func (s *appServer) handleLine(line []byte) {
	if len(line) == 0 {
		return
	}
	var msg map[string]any
	if err := json.Unmarshal(line, &msg); err != nil {
		return // Not JSON-RPC: ignore log lines.
	}
	rawID, hasID := msg["id"]
	if !hasID {
		return
	}
	idFloat, ok := rawID.(float64)
	if !ok {
		return
	}
	_, hasResult := msg["result"]
	_, hasError := msg["error"]
	if !hasResult && !hasError {
		return
	}
	id := int(idFloat)
	s.mu.Lock()
	ch, waiting := s.pending[id]
	if waiting {
		delete(s.pending, id)
	}
	s.mu.Unlock()
	if !waiting {
		return
	}
	if hasError && msg["error"] != nil {
		if em, ok := msg["error"].(map[string]any); ok {
			if m, ok := em["message"]; ok && m != nil {
				ch <- rpcResponse{err: &HookTrustError{Message: fmt.Sprint(m)}}
				return
			}
			ch <- rpcResponse{err: &HookTrustError{Message: fmt.Sprint(em)}}
			return
		}
	}
	if res, ok := msg["result"].(map[string]any); ok {
		ch <- rpcResponse{result: res}
		return
	}
	ch <- rpcResponse{result: map[string]any{}}
}

func (s *appServer) send(msg map[string]any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.stdin.Write(data)
	return err
}

func (s *appServer) call(method string, params map[string]any, timeout time.Duration) (map[string]any, error) {
	ch := make(chan rpcResponse, 1)
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.pending[id] = ch
	s.mu.Unlock()

	if err := s.send(map[string]any{"method": method, "id": id, "params": params}); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, &HookTrustError{Message: err.Error()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	select {
	case resp := <-ch:
		return resp.result, resp.err
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, &HookTrustError{Message: fmt.Sprintf("%s: no answer in %d s", method, int(timeout.Seconds()))}
	}
}

func (s *appServer) close() error {
	_ = s.stdin.Close()
	exited := make(chan error, 1)
	go func() {
		exited <- s.cmd.Wait()
	}()
	select {
	case err := <-exited:
		return err
	case <-time.After(10 * time.Second):
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		return <-exited
	}
}

func hooksOfListed(listed map[string]any) []TrustedHook {
	var out []TrustedHook
	data, _ := listed["data"].([]any)
	for _, item := range data {
		cwd, ok := item.(map[string]any)
		if !ok {
			continue
		}
		hooks, _ := cwd["hooks"].([]any)
		for _, h := range hooks {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			str := func(k string) string {
				if v, ok := hm[k]; ok && v != nil {
					return fmt.Sprint(v)
				}
				return ""
			}
			out = append(out, TrustedHook{
				Key:     str("key"),
				Command: str("command"),
				Source:  str("sourcePath"),
				Hash:    str("currentHash"),
				Status:  str("trustStatus"),
			})
		}
	}
	return out
}

func listFromServer(s *appServer, local cliutil.Local, hooksFile string) ([]TrustedHook, error) {
	listed, err := s.call("hooks/list", map[string]any{
		"cwds": []string{local.Home},
	}, 60*time.Second)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []TrustedHook
	for _, h := range hooksOfListed(listed) {
		if h.Source == hooksFile && !seen[h.Key] {
			seen[h.Key] = true
			out = append(out, h)
		}
	}
	return out, nil
}

// listHookTrust queries the agent's app server for trust state of hooks in hooksFile.
func listHookTrust(server []string, local cliutil.Local, hooksFile string) ([]TrustedHook, error) {
	s, err := startAppServer(server, trustEnv(local, hooksFile))
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.close() }()
	return listFromServer(s, local, hooksFile)
}

// trustHooks records trust for every hook in hooksFile matching commands, backing up
// config.toml first.
func trustHooks(server []string, local cliutil.Local, hooksFile string, commands map[string]bool, backup func(string) string) ([]TrustedHook, string, error) {
	s, err := startAppServer(server, trustEnv(local, hooksFile))
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = s.close() }()

	hooks, err := listFromServer(s, local, hooksFile)
	if err != nil {
		return nil, "", err
	}
	var todo []TrustedHook
	foundCmd := map[string]bool{}
	for _, h := range hooks {
		foundCmd[h.Command] = true
		if commands[h.Command] && !h.Trusted() {
			todo = append(todo, h)
		}
	}
	var missing []string
	for cmd := range commands {
		if !foundCmd[cmd] {
			missing = append(missing, cmd)
		}
	}
	if len(missing) > 0 {
		sortStrings(missing)
		return nil, "", &HookTrustError{
			Message: fmt.Sprintf("%s: not among the hooks the agent reads from %s", strings.Join(missing, ", "), hooksFile),
		}
	}
	if len(todo) == 0 {
		return []TrustedHook{}, "", nil
	}

	var backupCopy string
	if s.codexHome != "" {
		cfgPath := filepath.Join(s.codexHome, "config.toml")
		if info, statErr := os.Stat(cfgPath); statErr == nil && !info.IsDir() {
			backupCopy = backup(cfgPath)
			if err := copyFile(cfgPath, backupCopy, info.Mode().Perm()); err != nil {
				return nil, "", &HookTrustError{Message: err.Error()}
			}
		}
	}

	stateValue := make(map[string]any, len(todo))
	for _, h := range todo {
		stateValue[h.Key] = map[string]any{"trusted_hash": h.Hash}
	}
	if _, err := s.call("config/batchWrite", map[string]any{
		"edits": []map[string]any{
			{
				"keyPath":       "hooks.state",
				"value":         stateValue,
				"mergeStrategy": "upsert",
			},
		},
	}, 60*time.Second); err != nil {
		return nil, "", err
	}

	after, err := listFromServer(s, local, hooksFile)
	if err != nil {
		return nil, "", err
	}
	var still []string
	for _, h := range after {
		if commands[h.Command] && !h.Trusted() {
			still = append(still, h.Command)
		}
	}
	if len(still) > 0 {
		return nil, "", &HookTrustError{
			Message: "still not trusted after writing the trust: " + strings.Join(still, ", "),
		}
	}
	return todo, backupCopy, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, mode); err != nil {
		return err
	}
	return nil
}

func isNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
