// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package transport

import (
	"errors"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/context"
	"gvisor.dev/gvisor/pkg/syserr"
	"gvisor.dev/gvisor/pkg/waiter"
)

// TestSCMSenderBeforeSaveIdempotent verifies that calling beforeSave
// on an SCMSender whose host file descriptor is already closed (fd < 0)
// is a safe no-op and does not panic in fdnotifier.RemoveFD.
func TestSCMSenderBeforeSaveIdempotent(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("Socketpair failed: %v", err)
	}
	defer unix.Close(fds[1])

	q := &waiter.Queue{}
	ep, sysErr := NewSCMSender(fds[0], q, "test-addr")
	if sysErr != nil {
		unix.Close(fds[0])
		t.Fatalf("NewSCMSender failed: %v", sysErr)
	}
	if err := ep.Init(); err != nil {
		unix.Close(fds[0])
		t.Fatalf("Init failed: %v", err)
	}

	// First beforeSave cleans up the host FD and sets ep.fd = -1.
	ep.beforeSave()
	if ep.fd != -1 {
		t.Fatalf("after beforeSave, ep.fd = %d, want -1", ep.fd)
	}

	// Second beforeSave must be idempotent and must not panic on fdnotifier.RemoveFD(-1).
	ep.beforeSave()
}

// TestHostSenderClosedHostReadiness verifies that HostReadiness reports
// hangup and readable events when the host socket is closed (fd < 0) so that pollers
// are notified of EOF / disconnection.
func TestHostSenderClosedHostReadiness(t *testing.T) {
	c := &HostSender{fd: -1}

	mask := waiter.ReadableEvents | waiter.EventHUp | waiter.EventRdHUp | waiter.WritableEvents
	got := c.HostReadiness(mask)
	want := (waiter.ReadableEvents | waiter.WritableEvents | waiter.EventHUp | waiter.EventRdHUp) & mask
	if got != want {
		t.Fatalf("HostReadiness(%v) when fd < 0 = %v, want %v", mask, got, want)
	}

	// A severed socket reports writable.
	if gotOut := c.HostReadiness(waiter.EventOut); gotOut != waiter.EventOut {
		t.Errorf("HostReadiness(EventOut) when fd < 0 = %v, want %v", gotOut, waiter.EventOut)
	}

	// Querying EventHUp explicitly must return EventHUp.
	if gotHup := c.HostReadiness(waiter.EventHUp); gotHup != waiter.EventHUp {
		t.Errorf("HostReadiness(EventHUp) when fd < 0 = %v, want %v", gotHup, waiter.EventHUp)
	}

	// Querying EventIn explicitly must return EventIn.
	if gotIn := c.HostReadiness(waiter.EventIn); gotIn != waiter.EventIn {
		t.Errorf("HostReadiness(EventIn) when fd < 0 = %v, want %v", gotIn, waiter.EventIn)
	}
}

// TestConnectionedEndpointClosedHostReadiness verifies that connectionedEndpoint.Readiness
// properly propagates hangup and readable events when backed by a closed HostSender.
func TestConnectionedEndpointClosedHostReadiness(t *testing.T) {
	c := &HostSender{fd: -1}
	ep := &connectionedEndpoint{
		baseEndpoint: baseEndpoint{
			receiver: c,
			peer:     c,
		},
	}

	mask := waiter.EventIn | waiter.EventHUp | waiter.EventRdHUp | waiter.EventOut
	got := ep.Readiness(mask)
	want := (waiter.ReadableEvents | waiter.WritableEvents | waiter.EventHUp | waiter.EventRdHUp) & mask
	if got != want {
		t.Fatalf("Readiness(%v) for closed host endpoint = %v, want %v", mask, got, want)
	}
}

// TestSeveredRecvSend verifies that an SCMSender whose host fd was severed by
// beforeSave reports EOF on receive and EPIPE on send, never EBADF: the
// application's fd is still valid even though the sentry's host fd is gone.
func TestSeveredRecvSend(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("Socketpair failed: %v", err)
	}
	defer unix.Close(fds[1])

	ep, serr := NewSCMSender(fds[0], &waiter.Queue{}, "test-addr")
	if serr != nil {
		unix.Close(fds[0])
		t.Fatalf("NewSCMSender failed: %v", serr)
	}
	if err := ep.Init(); err != nil {
		unix.Close(fds[0])
		t.Fatalf("Init failed: %v", err)
	}

	ep.beforeSave()
	if ep.fd != -1 {
		t.Fatalf("after beforeSave, ep.fd = %d, want -1", ep.fd)
	}

	buf := [][]byte{make([]byte, 8)}
	if _, _, serr := ep.Recv(nil, buf, RecvArgs{}); serr != syserr.ErrClosedForReceive {
		t.Errorf("Recv on severed endpoint returned %v, want %v", serr, syserr.ErrClosedForReceive)
	}
	if _, _, serr := ep.Send(nil, [][]byte{{1}}, ControlMessages{}, Address{}); serr != syserr.ErrClosedForSend {
		t.Errorf("Send on severed endpoint returned %v, want %v", serr, syserr.ErrClosedForSend)
	}
}

func TestFailedHostWaiterRegistration(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[1])
	endpoint := baseEndpoint{WaitQueue: &waiter.Queue{}}
	peer, sysErr := NewSCMSender(fds[0], endpoint.WaitQueue, "")
	if sysErr != nil {
		unix.Close(fds[0])
		t.Fatal(sysErr)
	}
	if err := peer.Init(); err != nil {
		unix.Close(fds[0])
		t.Fatal(err)
	}
	defer peer.Release(context.Background()) // sender
	defer peer.Release(context.Background()) // receiver
	endpoint.peer = peer

	// Keep one working registration while a second host epoll update fails.
	live, ready := waiter.NewChannelEntry(waiter.EventIn)
	if err := endpoint.EventRegister(&live); err != nil {
		t.Fatal(err)
	}
	defer endpoint.EventUnregister(&live)
	null, err := unix.Open("/dev/null", unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(null)
	if err := unix.Dup3(null, fds[0], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	entry, ch := waiter.NewChannelEntry(waiter.EventIn)
	if got, want := endpoint.EventRegister(&entry), error(unix.EPERM); !errors.Is(got, want) {
		t.Fatalf("EventRegister: got %v, want %v", got, want)
	}
	endpoint.WaitQueue.Notify(waiter.EventIn)
	select {
	case <-ready:
	default:
		t.Error("existing registration did not receive the notification")
	}
	select {
	case <-ch:
		t.Fatal("failed registration received a notification")
	default:
	}
}

type recordingBoundSocketFD struct {
	fd        int
	closes    int
	backlogs  []int32
	listenErr error
}

func newRecordingBoundSocketFD(t *testing.T) *recordingBoundSocketFD {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
	})
	return &recordingBoundSocketFD{fd: fds[0]}
}

func (f *recordingBoundSocketFD) Close(context.Context) {
	f.closes++
	_ = unix.Close(f.fd)
}

func (f *recordingBoundSocketFD) NotificationFD() int32 { return int32(f.fd) }

func (f *recordingBoundSocketFD) Listen(_ context.Context, backlog int32) error {
	f.backlogs = append(f.backlogs, backlog)
	return f.listenErr
}

func (f *recordingBoundSocketFD) Accept(context.Context) (int, error) { return 0, nil }

func TestConnectionedEndpointBeforeSavePreservesHostBinding(t *testing.T) {
	t.Parallel()
	bound := newRecordingBoundSocketFD(t)
	accepted := make(chan *connectionedEndpoint, 1)
	accepted <- &connectionedEndpoint{}
	ep := &connectionedEndpoint{
		baseEndpoint: baseEndpoint{WaitQueue: &waiter.Queue{}},
		acceptedChan: accepted,
	}
	if err := ep.SetBoundSocketFD(context.Background(), bound); err != nil {
		t.Fatal(err)
	}
	// Socket.Bind records the guest path after gofer installs the host binding.
	ep.path = "saved.sock"
	defer ep.ResetBoundSocketFD(context.Background())

	// Serialization must not destroy source ownership or pending accepted
	// connections. Repeated saves must retain the same listener.
	ep.beforeSave()
	ep.beforeSave()
	if ep.boundSocketFD != bound {
		t.Fatal("source host-bound FD changed during save")
	}
	if !ep.ShouldRestoreBoundSocketFD() {
		t.Fatal("active host binding not marked for restoration")
	}
	field, ok := reflect.TypeOf(*ep).FieldByName("boundSocketFD")
	if !ok || field.Tag.Get("state") != "nosave" {
		t.Fatalf("boundSocketFD serialization tag = %q, want nosave", field.Tag.Get("state"))
	}
	if bound.closes != 0 {
		t.Fatalf("host-bound FD was closed %d times, want 0", bound.closes)
	}
	if got, want := ep.acceptedChan, accepted; got != want {
		t.Fatalf("pending accepted-connection queue changed after save")
	}
	if got, want := len(ep.acceptedChan), 1; got != want {
		t.Fatalf("accepted queue length = %d, want %d", got, want)
	}
}

func TestConnectionedEndpointRestoreBoundSocketFD(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		listening    bool
		listenErr    error
		wantBacklogs []int32
		wantFD       bool
	}{
		{name: "listening", listening: true, wantBacklogs: []int32{2}, wantFD: true},
		{name: "bound only", wantFD: true},
		{name: "listen failure", listening: true, listenErr: unix.EADDRINUSE, wantBacklogs: []int32{2}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var accepted chan *connectionedEndpoint
			if tc.listening {
				accepted = make(chan *connectionedEndpoint, 2)
				accepted <- &connectionedEndpoint{}
			}
			ep := &connectionedEndpoint{
				baseEndpoint:         baseEndpoint{WaitQueue: &waiter.Queue{}, path: "saved.sock"},
				acceptedChan:         accepted,
				restoreBoundSocketFD: true,
			}
			t.Cleanup(func() { ep.ResetBoundSocketFD(context.Background()) })
			bound := newRecordingBoundSocketFD(t)
			bound.listenErr = tc.listenErr

			err := ep.RestoreBoundSocketFD(context.Background(), bound)
			if tc.listenErr == nil && err != nil {
				t.Fatalf("RestoreBoundSocketFD: %v", err)
			}
			if tc.listenErr != nil && err == nil {
				t.Fatal("RestoreBoundSocketFD succeeded despite Listen failure")
			}
			if len(bound.backlogs) != len(tc.wantBacklogs) {
				t.Fatalf("backlog calls = %v, want %v", bound.backlogs, tc.wantBacklogs)
			}
			for i := range tc.wantBacklogs {
				if bound.backlogs[i] != tc.wantBacklogs[i] {
					t.Errorf("backlog = %d, want %d", bound.backlogs[i], tc.wantBacklogs[i])
				}
			}
			if tc.wantFD {
				if ep.boundSocketFD != bound {
					t.Fatal("restored host-bound FD was not installed")
				}
				if bound.closes != 0 {
					t.Fatalf("restored FD closed %d times, want 0", bound.closes)
				}
			} else {
				if ep.boundSocketFD != nil {
					t.Fatal("failed restoration retained an FD")
				}
				if bound.closes != 1 {
					t.Fatalf("failed restoration closed FD %d times, want 1", bound.closes)
				}
			}
			if got, want := ep.acceptedChan, accepted; got != want {
				t.Fatal("accepted queue changed during FD restoration")
			}
			if got, want := ep.path, "saved.sock"; got != want {
				t.Fatalf("saved path = %q, want %q", got, want)
			}
		})
	}
}

func TestConnectionedEndpointRestoreBoundSocketFDRejectsInvalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		hasOldFD  bool
		shouldRun bool
	}{
		{name: "already installed", hasOldFD: true, shouldRun: true},
		{name: "not host bound at save", shouldRun: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			accepted := make(chan *connectionedEndpoint, 1)
			accepted <- &connectionedEndpoint{}
			ep := &connectionedEndpoint{
				baseEndpoint:         baseEndpoint{WaitQueue: &waiter.Queue{}},
				acceptedChan:         accepted,
				restoreBoundSocketFD: tc.shouldRun,
			}
			t.Cleanup(func() { ep.ResetBoundSocketFD(context.Background()) })
			var original *recordingBoundSocketFD
			if tc.hasOldFD {
				original = newRecordingBoundSocketFD(t)
				if err := ep.SetBoundSocketFD(context.Background(), original); err != nil {
					t.Fatal(err)
				}
			}
			ep.path = "saved.sock"
			bound := newRecordingBoundSocketFD(t)

			if err := ep.RestoreBoundSocketFD(context.Background(), bound); err == nil {
				t.Fatal("invalid restoration succeeded")
			}
			if bound.closes != 1 {
				t.Fatalf("rejected FD closed %d times, want 1", bound.closes)
			}
			if tc.hasOldFD {
				if ep.boundSocketFD != original {
					t.Fatal("existing FD was replaced during invalid restoration")
				}
			} else if ep.boundSocketFD != nil {
				t.Fatal("inactive host binding gained an FD during restoration")
			}
			if original != nil && original.closes != 0 {
				t.Fatalf("existing FD closed %d times, want 0", original.closes)
			}
			if got, want := len(ep.acceptedChan), 1; got != want {
				t.Fatalf("accepted queue length = %d, want %d", got, want)
			}
		})
	}
}
