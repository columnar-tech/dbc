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

package packslip

import (
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"regexp"
)

// The last character of a fingerprint carries two padding bits, which must be
// zero, so only every fourth letter of the alphabet can end one.
var (
	fingerprintForm     = regexp.MustCompile(`^ps1_[a-z2-7]{25}[aeimquy4]$`)
	fingerprintEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	decimalID           = regexp.MustCompile(`^[0-9]+$`)
)

// SignerFingerprint returns the fingerprint of the repository that signs a
// project's releases, such as ps1_snirenkjwr7m5ozgcufameodnm. The issuer and
// the repository ID must be as the certificate records them. There is no
// fingerprint, and the result is empty, unless the ID is a decimal number.
func SignerFingerprint(issuer, repositoryID string) string {
	if issuer == "" || !decimalID.MatchString(repositoryID) {
		return ""
	}
	sum := sha256.Sum256([]byte("packslip-signer-v1\x00" + issuer + "\x00" + repositoryID))
	return "ps1_" + fingerprintEncoding.EncodeToString(sum[:16])
}

// ValidateFingerprint reports whether text is a signer fingerprint in its only
// valid spelling.
func ValidateFingerprint(text string) error {
	if !fingerprintForm.MatchString(text) {
		return fmt.Errorf("packslip: %q is not a signer fingerprint", text)
	}
	return nil
}
