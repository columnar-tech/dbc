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

// Package signingkey holds what dbc's packages share about loading signing
// keys without making it part of dbc's public API.
package signingkey

// InvalidKeyError reports that the data read for a signing key does not hold
// a usable public key. It keeps the message of its cause, so wrapping an
// error in it changes no output; callers find it with errors.As.
type InvalidKeyError struct {
	Err error
}

func (e *InvalidKeyError) Error() string { return e.Err.Error() }
func (e *InvalidKeyError) Unwrap() error { return e.Err }
