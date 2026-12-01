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

package specutils

import (
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
)

func TestValidateMountsCgroupOptions(t *testing.T) {
	checkpoint := specs.Mount{
		Destination: "/sys/fs/cgroup",
		Type:        "cgroup",
		Options: []string{
			"nosuid", "noexec", "nodev", "relatime", "rw", "nsdelegate", "memory_recursiveprot",
		},
	}

	for _, test := range []struct {
		name    string
		restore specs.Mount
		wantErr bool
	}{
		{
			name: "host generated options may be absent on restore",
			restore: specs.Mount{
				Destination: "/sys/fs/cgroup",
				Type:        "cgroup",
				Options:     []string{"nosuid", "noexec", "nodev", "relatime"},
			},
		},
		{
			name: "explicit read-only restore is rejected",
			restore: specs.Mount{
				Destination: "/sys/fs/cgroup",
				Type:        "cgroup",
				Options:     []string{"nosuid", "noexec", "nodev", "relatime", "ro"},
			},
			wantErr: true,
		},
		{
			name: "normalization does not apply to other mounts",
			restore: specs.Mount{
				Destination: "/sys/fs/cgroup",
				Type:        "tmpfs",
				Options:     []string{"nosuid", "noexec", "nodev", "relatime"},
			},
			wantErr: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateMounts("Mounts", "container", []specs.Mount{checkpoint}, []specs.Mount{test.restore})
			if (err != nil) != test.wantErr {
				t.Fatalf("validateMounts() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}
