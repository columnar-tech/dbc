// Copyright 2026 Columnar Technologies Inc.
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

// Package registryindex holds the opaque snapshot shared by registry clients
// and the in-module code that needs to enumerate entries.
package registryindex

type Snapshot[D any] struct {
	drivers   []D
	succeeded int
	failures  error
}

func New[D any](drivers []D, succeeded int, failures error) *Snapshot[D] {
	return &Snapshot[D]{drivers: drivers, succeeded: succeeded, failures: failures}
}

func Entries[D any](index *Snapshot[D]) []D { return index.drivers }

func Failures[D any](index *Snapshot[D]) error { return index.failures }

func Succeeded[D any](index *Snapshot[D]) int { return index.succeeded }
