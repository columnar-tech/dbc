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

// Package packslipverify verifies Packslip release bundles: Sigstore bundles
// (v0.3) holding a DSSE envelope with an in-toto payload, signed keylessly
// (the "sigstore-oidc" scheme).
//
// The package answers one question: is this bundle cryptographically valid,
// and which signing certificate claims does it carry? It does not decide
// whether the signer is trusted. Callers must apply the Packslip consumer
// rules to the returned [packslip.Claims] and parse the returned payload
// themselves.
package packslipverify

import "net/http"

// Config configures [New].
type Config struct {
	// HTTPClient is used for Sigstore TUF requests. It is never modified; its
	// redirect policy applies, and HTTPS to HTTP redirects are refused as well.
	// Nil selects a client with dial, TLS handshake, response header and
	// overall timeouts.
	HTTPClient *http.Client

	// CacheDir is the absolute directory that holds the TUF metadata cache and
	// its lock file. Empty selects the sigstore-tuf directory under dbc's
	// user cache directory (see internal.GetUserCachePath).
	CacheDir string

	// TrustedRootJSON, if set, is a Sigstore trusted root that is used
	// instead of the public-good TUF repository. It is parsed once by New;
	// verification then makes no network, cache or lock access. The root is
	// never refreshed, so a long-lived Verifier does not see key rotations or
	// revocations; it is meant for tests and pinned offline setups.
	TrustedRootJSON []byte
}
