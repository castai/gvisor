// Copyright 2021 The gVisor Authors.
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

package network

import (
	"fmt"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport"
)

// Resume implements tcpip.ResumableEndpoint.Resume.
func (e *Endpoint) Resume(s *stack.Stack) error {
	_, _, err := e.resume(s, false /* move */)
	return err
}

// ResumeAndMove is Resume for an endpoint that can follow a moved address. A
// connected endpoint whose local address the stack lost at restore (see
// stack.Stack.SetAddressesMovedAtRestore) continues on the address that the
// stack uses to reach its peer. When the endpoint moved, ResumeAndMove returns
// its ID from before the move, so that the caller can register it again.
func (e *Endpoint) ResumeAndMove(s *stack.Stack) (previous stack.TransportEndpointID, moved bool, err error) {
	return e.resume(s, true /* move */)
}

func (e *Endpoint) resume(s *stack.Stack, move bool) (stack.TransportEndpointID, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.stack = s
	for m := range e.multicastMemberships {
		proto, err := e.multicastNetProto(m.multicastAddr)
		if err != nil {
			return stack.TransportEndpointID{}, false, fmt.Errorf("non multicast address in an existing membership during Resume: %s", err)
		}
		if err := e.stack.JoinGroup(proto, m.nicID, m.multicastAddr); err != nil {
			return stack.TransportEndpointID{}, false, fmt.Errorf("e.stack.JoinGroup(%d, %d, %s): %s", proto, m.nicID, m.multicastAddr, err)
		}
	}

	info := e.Info()

	switch state := e.State(); state {
	case transport.DatagramEndpointStateInitial, transport.DatagramEndpointStateClosed:
	case transport.DatagramEndpointStateBound:
		if info.ID.LocalAddress.BitLen() != 0 && !e.isBroadcastOrMulticast(info.RegisterNICID, e.effectiveNetProto, info.ID.LocalAddress) {
			if e.stack.CheckLocalAddress(info.RegisterNICID, e.effectiveNetProto, info.ID.LocalAddress) == 0 {
				return stack.TransportEndpointID{}, false, fmt.Errorf("got e.stack.CheckLocalAddress(%d, %d, %s) = 0, want != 0", info.RegisterNICID, e.effectiveNetProto, info.ID.LocalAddress)
			}
		}
	case transport.DatagramEndpointStateConnected:
		var err tcpip.Error
		multicastLoop := e.ops.GetMulticastLoop()
		// Release the connectedRoute if present.
		if e.connectedRoute != nil {
			e.connectedRoute.Release()
		}
		localAddr := info.ID.LocalAddress
		moved := move && e.stack.MovedAtRestore(localAddr)
		if moved {
			localAddr = tcpip.Address{}
		}
		e.connectedRoute, err = e.stack.FindRoute(info.RegisterNICID, localAddr, info.ID.RemoteAddress, e.effectiveNetProto, multicastLoop)
		if err != nil {
			return stack.TransportEndpointID{}, false, fmt.Errorf("e.stack.FindRoute(%d, %s, %s, %d, %t): %s", info.RegisterNICID, localAddr, info.ID.RemoteAddress, e.effectiveNetProto, multicastLoop, err)
		}
		if moved {
			previous := info.ID
			info.ID.LocalAddress = e.connectedRoute.LocalAddress()
			e.setInfo(info)
			return previous, true, nil
		}
	default:
		panic(fmt.Sprintf("unhandled state = %s", state))
	}
	return stack.TransportEndpointID{}, false, nil
}
