// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package proc

import (
	"context"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/containerd/console"
	"github.com/containerd/containerd/v2/pkg/stdio"
	runc "github.com/containerd/go-runc"
	"gvisor.dev/gvisor/pkg/shim/v1/extension"
	"gvisor.dev/gvisor/pkg/shim/v1/runsccmd"
)

// fakePlatform is a no-op stdio.Platform.
type fakePlatform struct{}

func (fakePlatform) CopyConsole(ctx context.Context, con console.Console, id, stdin, stdout, stderr string, wg *sync.WaitGroup) (console.Console, error) {
	return con, nil
}

func (fakePlatform) ShutdownConsole(context.Context, console.Console) error { return nil }

func (fakePlatform) Close() error { return nil }

// closerIO records whether it was closed. The embedded interface is nil; only
// the methods below are called.
type closerIO struct {
	runc.IO
	closed bool
}

func (c *closerIO) Close() error {
	c.closed = true
	return nil
}

func (c *closerIO) Set(*exec.Cmd) {}

// TestCreatedStateStartFailureWithoutIO verifies that a failed start does not
// panic when p.io is nil, as Init.Create leaves it for a terminal.
func TestCreatedStateStartFailureWithoutIO(t *testing.T) {
	p := New("id", &runsccmd.Runsc{Command: "/nonexistent-runsc"}, stdio.Stdio{Terminal: true})
	p.Platform = fakePlatform{}
	p.Sandbox = false

	if err := p.Start(t.Context()); err == nil {
		t.Fatal("Start() succeeded, want error")
	}
	if _, ok := p.initState.(*stoppedState); !ok {
		t.Errorf("initState = %T, want *stoppedState", p.initState)
	}
	if got := p.ExitStatus(); got != InternalErrorCode {
		t.Errorf("ExitStatus() = %d, want %d", got, InternalErrorCode)
	}
}

// TestCreatedStateStartFailureClosesIO verifies that the failure path still
// closes the IO when it exists.
func TestCreatedStateStartFailureClosesIO(t *testing.T) {
	p := New("id", &runsccmd.Runsc{Command: "/nonexistent-runsc"}, stdio.Stdio{})
	p.Platform = fakePlatform{}
	p.Sandbox = false
	cio := &closerIO{}
	p.io = cio

	if err := p.Start(t.Context()); err == nil {
		t.Fatal("Start() succeeded, want error")
	}
	if !cio.closed {
		t.Error("process IO was not closed on start failure")
	}
	if _, ok := p.initState.(*stoppedState); !ok {
		t.Errorf("initState = %T, want *stoppedState", p.initState)
	}
}

// TestCreatedStateStartFailureSandbox verifies that a sandbox that fails to
// start or restore is stopped and reports its exit. Containerd waits for that
// exit before it removes the sandbox.
func TestCreatedStateStartFailureSandbox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(context.Context, *Init) error
	}{
		{
			name:  "start",
			start: func(ctx context.Context, p *Init) error { return p.Start(ctx) },
		},
		{
			name: "restore",
			start: func(ctx context.Context, p *Init) error {
				return p.Restore(ctx, &extension.RestoreConfig{ImagePath: "/nonexistent-image"})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "sandbox-" + tc.name
			p := New(id, &runsccmd.Runsc{Command: "/nonexistent-runsc"}, stdio.Stdio{Terminal: true})
			p.Platform = fakePlatform{}
			p.Sandbox = true

			if err := tc.start(t.Context(), p); err == nil {
				t.Fatal("start succeeded, want error")
			}
			if _, ok := p.initState.(*stoppedState); !ok {
				t.Errorf("initState = %T, want *stoppedState", p.initState)
			}
			if got := p.ExitStatus(); got != InternalErrorCode {
				t.Errorf("ExitStatus() = %d, want %d", got, InternalErrorCode)
			}
			timeout := time.After(10 * time.Second)
			for {
				select {
				case e := <-ExitCh:
					if e.ID != id {
						continue
					}
					if e.Status != InternalErrorCode {
						t.Errorf("exit status = %d, want %d", e.Status, InternalErrorCode)
					}
					return
				case <-timeout:
					t.Fatal("no exit was reported for the sandbox")
				}
			}
		})
	}
}
