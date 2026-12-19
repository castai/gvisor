// Copyright 2018 The gVisor Authors.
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

package udp

import (
	"context"

	"gvisor.dev/gvisor/pkg/log"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/ports"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// afterLoad is invoked by stateify.
func (e *endpoint) afterLoad(ctx context.Context) {
	e.stack.RegisterRestoredEndpoint(e)
}

// beforeSave is invoked by stateify.
//
// +checklocksexclude:e.rcvMu
func (e *endpoint) beforeSave() {
	e.freeze()
	e.stack.RegisterResumableEndpoint(e)
}

// Restore implements stack.RestoredEndpoint.Restore.
//
// +checklocksexclude:e.rcvMu
// +checklocksexclude:e.mu
func (e *endpoint) Restore(s *stack.Stack) {
	e.mu.Lock()
	defer e.mu.Unlock()

	previous, moved, err := e.net.ResumeAndMove(s)
	if err != nil {
		log.Warningf("Closing the UDP endpoint as it cannot be restored, err: %v", err)
		e.closeLocked()
		return
	}
	if moved {
		if err := e.moveRegistrationLocked(previous); err != nil {
			log.Warningf("Closing the UDP endpoint as it cannot move from %s, err: %s", previous.LocalAddress, err)
			e.closeLocked()
			return
		}
		log.Infof("moved the local address of a UDP endpoint from %s to %s", previous.LocalAddress, e.net.Info().ID.LocalAddress)
	}

	e.thaw()
	e.ops.InitHandler(e, e.stack, tcpip.GetStackSendBufferLimits, tcpip.GetStackReceiveBufferLimits)
}

// moveRegistrationLocked moves the endpoint's port reservation and its
// registration from the saved ID, previous, to the endpoint's ID after it
// moved to a new local address.
//
// +checklocks:e.mu
func (e *endpoint) moveRegistrationLocked(previous stack.TransportEndpointID) tcpip.Error {
	previous.LocalPort = e.localPort
	previous.RemotePort = e.remotePort
	e.stack.UnregisterTransportEndpoint(e.effectiveNetProtos, ProtocolNumber, previous, e, e.boundPortFlags, e.boundBindToDevice)
	e.stack.ReleasePort(ports.Reservation{
		Networks:     e.effectiveNetProtos,
		Transport:    ProtocolNumber,
		Addr:         previous.LocalAddress,
		Port:         previous.LocalPort,
		Flags:        e.boundPortFlags,
		BindToDevice: e.boundBindToDevice,
	})

	next := e.net.Info().ID
	next.LocalPort = e.localPort
	next.RemotePort = e.remotePort
	portRes := ports.Reservation{
		Networks:     e.effectiveNetProtos,
		Transport:    ProtocolNumber,
		Addr:         next.LocalAddress,
		Port:         next.LocalPort,
		Flags:        e.boundPortFlags,
		BindToDevice: e.boundBindToDevice,
	}
	if _, err := e.stack.ReservePort(e.stack.SecureRNG(), portRes, nil /* testPort */); err != nil {
		return err
	}
	if err := e.stack.RegisterTransportEndpoint(e.effectiveNetProtos, ProtocolNumber, next, e, e.boundPortFlags, e.boundBindToDevice); err != nil {
		e.stack.ReleasePort(portRes)
		return err
	}
	return nil
}

// Resume implements stack.ResumableEndpoint.Resume.
//
// +checklocksexclude:e.rcvMu
func (e *endpoint) Resume() {
	e.thaw()
}
