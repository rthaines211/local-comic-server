package mcpserver

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// LCS gives this program the comic server's address and password once, as it starts.
// When one of them changes in LCS, Claude goes on talking to this program, so it has
// LCS start another one, which gets the new ones, and hands each question on to it.
// Nothing secret passes between the two.

// TestClient is the name LCS gives when it asks a question itself, to try the
// connection. That isn't Claude using it.
const TestClient = "lcs-test"

type tryOut struct{}

// successor is the program with the newest login, started when one is needed.
type successor struct {
	start func() *exec.Cmd // nil when there's no LCS beside this program

	mu      sync.Mutex
	stamp   string // the one it was started at
	session *mcp.ClientSession
}

// oldCalls is how long an earlier successor still has for what it is answering.
const oldCalls = 5 * time.Minute

// besideLCS starts the LCS this program came with.
func besideLCS() func() *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	app := filepath.Join(filepath.Dir(self), "LCS")
	if info, err := os.Stat(app); err != nil || info.IsDir() || filepath.Base(self) == "LCS" {
		return nil
	}
	return func() *exec.Cmd {
		cmd := exec.Command(app, "--claude")
		cmd.Stderr = os.Stderr
		return cmd
	}
}

// at gives the successor for this stamp.
func (n *successor) at(ctx context.Context, stamp, client string) (*mcp.ClientSession, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.session != nil && n.stamp == stamp {
		return n.session, nil
	}
	n.end(oldCalls)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s, err := mcp.NewClient(&mcp.Implementation{Name: client, Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: n.start()}, nil)
	if err != nil {
		return nil, err
	}
	n.session, n.stamp = s, stamp
	return s, nil
}

// end lets go of the session. n.mu is held.
func (n *successor) end(after time.Duration) {
	if s := n.session; s != nil {
		n.session = nil
		time.AfterFunc(after, func() { s.Close() })
	}
}

// failed forgets a session that broke off, so that the next question starts another.
func (n *successor) failed(s *mcp.ClientSession) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.session == s {
		n.end(0)
	}
}

// handOn answers every tool call, here or through the successor.
func (t *tools) handOn(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok {
			return next(ctx, method, req)
		}
		client := "lcs"
		if p := call.Session.InitializeParams(); p != nil && p.ClientInfo != nil && p.ClientInfo.Name == TestClient {
			client = TestClient
			ctx = context.WithValue(ctx, tryOut{}, true)
		}
		stamp, changed := t.cfg.changed()
		if !changed || t.next.start == nil {
			return next(ctx, method, req)
		}
		s, err := t.next.at(ctx, stamp, client)
		if err != nil {
			return next(ctx, method, req) // which says to open Claude again
		}
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: call.Params.Name, Arguments: call.Params.Arguments})
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		t.next.failed(s)
		why := msgBrokeOff
		switch call.Params.Name { // it may have been done
		case "add_to_queue":
			why = msgUnsure
		case "save_match":
			why = msgMatchUnsure
		}
		out := &mcp.CallToolResult{}
		out.SetError(errors.New(why))
		return out, nil
	}
}
