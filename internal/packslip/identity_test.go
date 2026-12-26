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
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestForgeIdentityVectors(t *testing.T) {
	var vectors struct {
		Cases []struct {
			Name string `json:"name"`
			Pin  struct {
				Project      string `json:"project"`
				RepositoryID string `json:"repository_id"`
			} `json:"pin"`
			PreviousSigner string `json:"previous_signer"`
			Requested      string `json:"requested"`
			Release        struct {
				Project     string `json:"project"`
				Signer      string `json:"signer"`
				Certificate struct {
					URI string `json:"uri"`
					ID  string `json:"id"`
				} `json:"certificate"`
			} `json:"release"`
			Expect struct {
				Outcome string `json:"outcome"`
				Reason  string `json:"reason"`
				// SignerContinues is nil when the case does not say.
				SignerContinues *bool `json:"signer_continues"`
			} `json:"expect"`
		} `json:"cases"`
	}
	readJSON(t, "testdata/forge-identity.json", &vectors)
	reasons := map[string]error{
		"different-repository": errDifferentRepository,
		"project-mismatch":     errProjectMismatch,
	}
	github, gitlab, signers := 0, 0, 0
	for _, c := range vectors.Cases {
		t.Run(c.Name, func(t *testing.T) {
			claims := Claims{
				Issuer:                     GitHubIssuer,
				SubjectAlternativeName:     c.Release.Signer + "@refs/tags/v1.0.0",
				SourceRepositoryURI:        c.Release.Certificate.URI,
				SourceRepositoryIdentifier: c.Release.Certificate.ID,
			}
			pin := Pin{Source: "the test", RepositoryID: c.Pin.RepositoryID}
			renamed, err := checkProject(c.Requested, c.Release.Project, claims, []Pin{pin})
			if strings.HasPrefix(c.Requested, "gitlab.com/") {
				gitlab++
				if err == nil || !strings.Contains(err.Error(), "only github.com projects are supported") {
					t.Fatalf("err = %v, want unsupported project", err)
				}
				return
			}
			github++
			switch c.Expect.Outcome {
			case "same", "renamed":
				if err != nil || renamed != (c.Expect.Outcome == "renamed") {
					t.Fatalf("got renamed = %t, %v; want %s", renamed, err, c.Expect.Outcome)
				}
			case "refuse":
				want, ok := reasons[c.Expect.Reason]
				if !ok || !errors.Is(err, want) {
					t.Fatalf("err = %v, want %s", err, c.Expect.Reason)
				}
			default:
				t.Fatalf("unknown outcome %q", c.Expect.Outcome)
			}
			if c.Expect.SignerContinues != nil {
				signers++
				before := parseSigner(SignerRecord{Project: c.Pin.Project, Identity: c.PreviousSigner + "@refs/tags/v0.9.0"})
				after := parseSigner(SignerRecord{Project: c.Release.Project, Identity: claims.SubjectAlternativeName})
				if (before == after) != *c.Expect.SignerContinues {
					t.Errorf("signers %+v and %+v; want continues = %t", before, after, *c.Expect.SignerContinues)
				}
			}
		})
	}
	if github != 22 || gitlab != 2 || signers != 12 {
		t.Errorf("ran %d GitHub and %d GitLab cases and compared %d signers, want 22, 2 and 12", github, gitlab, signers)
	}
}

func TestSignerFingerprintVectors(t *testing.T) {
	var vectors struct {
		Cases []struct {
			Name         string `json:"name"`
			Kind         string `json:"kind"`
			Issuer       string `json:"issuer"`
			RepositoryID string `json:"repository_id"`
			Pin          string `json:"pin"`
			Expect       string `json:"expect"`
		} `json:"cases"`
	}
	readJSON(t, "testdata/signer-fingerprint.json", &vectors)
	if len(vectors.Cases) != 28 {
		t.Errorf("got %d cases, want 28", len(vectors.Cases))
	}
	for _, c := range vectors.Cases {
		t.Run(c.Name, func(t *testing.T) {
			switch c.Kind {
			case "derive":
				if got := SignerFingerprint(c.Issuer, c.RepositoryID); got != c.Expect {
					t.Errorf("got %q, want %q", got, c.Expect)
				}
			case "parse":
				if err := ValidateFingerprint(c.Pin); (err == nil) != (c.Expect == "valid") {
					t.Errorf("err = %v, want %s", err, c.Expect)
				}
			case "check":
				_, err := Pin{Source: "the test", Fingerprint: c.Pin}.check(Claims{
					Issuer: c.Issuer, SourceRepositoryIdentifier: c.RepositoryID,
				})
				switch c.Expect {
				case "match":
					if err != nil {
						t.Error(err)
					}
				case "mismatch":
					if !errors.Is(err, errDifferentRepository) {
						t.Errorf("err = %v, want a mismatch", err)
					}
				case "no-repository-id":
					if err == nil || !strings.Contains(err.Error(), "no usable repository ID") {
						t.Errorf("err = %v, want no repository ID", err)
					}
				default:
					t.Fatalf("unknown expectation %q", c.Expect)
				}
			default:
				t.Fatalf("unknown kind %q", c.Kind)
			}
		})
	}
}

func TestValidateFingerprintRejectsNewline(t *testing.T) {
	if ValidateFingerprint("ps1_snirenkjwr7m5ozgcufameodnm\n") == nil {
		t.Error("accepted a trailing newline")
	}
}

const (
	testWorkflow    = "https://github.com/o/r/.github/workflows/release.yml@refs/tags/v1.0.0"
	otherWorkflow   = "https://github.com/shared/ci/.github/workflows/release.yml@refs/heads/main"
	testFingerprint = "ps1_snirenkjwr7m5ozgcufameodnm" // of ID 922514152
)

// testRelease is a release of github.com/o/r whose statement and certificate
// agree.
func testRelease() (project string, identity map[string]any, c Claims) {
	return "github.com/o/r",
		map[string]any{"scheme": SchemeKeyless, "key_id": testWorkflow, "issuer": GitHubIssuer},
		Claims{
			Issuer:                     GitHubIssuer,
			SubjectAlternativeName:     testWorkflow,
			SourceRepositoryURI:        "https://github.com/o/r",
			SourceRepositoryIdentifier: "922514152",
			BuildSignerURI:             testWorkflow,
		}
}

func TestAuthenticateRelease(t *testing.T) {
	type release struct {
		requested, project string
		identity           map[string]any
		claims             Claims
		pins               []Pin
	}
	signedBy := func(r *release, workflow string) {
		r.identity["key_id"] = workflow
		r.claims.SubjectAlternativeName = workflow
	}
	movedTo := func(r *release, repository string) {
		r.project = "github.com/" + repository
		r.claims.SourceRepositoryURI = "https://github.com/" + repository
	}
	tests := []struct {
		name    string
		change  func(r *release)
		renamed bool
		wantErr string // empty if accepted
	}{
		{name: "first use", change: func(*release) {}},
		{name: "every pin matches", change: func(r *release) {
			r.pins = []Pin{{Source: "a", RepositoryID: "922514152"}, {Source: "b", Fingerprint: testFingerprint}}
		}},
		{name: "one of two pins differs", change: func(r *release) {
			r.pins = []Pin{{Source: "a", RepositoryID: "922514152"}, {Source: "dbc.lock", RepositoryID: "1"}}
		}, wantErr: `dbc.lock pins "1"`},
		{name: "a pin's ID differs from its fingerprint", change: func(r *release) {
			r.pins = []Pin{{Source: "a", RepositoryID: "1", Fingerprint: testFingerprint}}
		}, wantErr: `a pins "1"`},
		{name: "empty pin", change: func(r *release) { r.pins = []Pin{{Source: "a"}} }, wantErr: "the pin from a is empty"},
		{name: "malformed fingerprint", change: func(r *release) {
			r.pins = []Pin{{Source: "a", Fingerprint: "ps2_snirenkjwr7m5ozgcufameodnm"}}
		}, wantErr: "not a signer fingerprint"},

		{name: "key scheme", change: func(r *release) {
			r.identity = map[string]any{"scheme": SchemeKey, "key_id": "5A0A0B8B9C6D7E1F"}
		}, wantErr: `signing scheme "sigstore-key"`},
		{name: "another declared signer", change: func(r *release) { r.identity["key_id"] = otherWorkflow }, wantErr: "declares the signer"},
		{name: "declared signer in another case", change: func(r *release) {
			r.identity["key_id"] = strings.Replace(testWorkflow, "/o/r/", "/O/r/", 1)
		}, wantErr: "declares the signer"},
		{name: "declared signer without its ref", change: func(r *release) {
			r.identity["key_id"], _, _ = strings.Cut(testWorkflow, "@")
		}, wantErr: "declares the signer"},
		{name: "declared signer matches only the build signer", change: func(r *release) {
			r.claims.SubjectAlternativeName = otherWorkflow
		}, wantErr: "declares the signer"},
		{name: "build signer is not compared", change: func(r *release) { r.claims.BuildSignerURI = otherWorkflow }},
		{name: "another declared issuer", change: func(r *release) { r.identity["issuer"] = "https://gitlab.com" }, wantErr: "declares the issuer"},
		{name: "not the forge's issuer", change: func(r *release) {
			r.identity["issuer"], r.claims.Issuer = "https://gitlab.com", "https://gitlab.com"
		}, wantErr: "must be signed through"},

		{name: "reusable workflow of another repository", change: func(r *release) { signedBy(r, otherWorkflow) }},
		{name: "another repository calls the project's workflow", change: func(r *release) {
			r.claims.SourceRepositoryURI = "https://github.com/evil/r"
		}, wantErr: "certificate is for the repository"},
		{name: "source repository only starts with the name", change: func(r *release) {
			r.claims.SourceRepositoryURI = "https://github.com/o/r-extra"
		}, wantErr: "certificate is for the repository"},
		{name: "source repository with .git", change: func(r *release) {
			r.claims.SourceRepositoryURI = "https://github.com/o/r.git"
		}, wantErr: "certificate is for the repository"},
		{name: "source repository with a non-ASCII case variant", change: func(r *release) {
			r.requested, r.project = "github.com/o/k", "github.com/o/k"
			r.claims.SourceRepositoryURI = "https://github.com/o/\u212a" // Kelvin sign
		}, wantErr: "certificate is for the repository"},
		{name: "no source repository", change: func(r *release) { r.claims.SourceRepositoryURI = "" }},
		{name: "no source repository, workflow in another case", change: func(r *release) {
			r.claims.SourceRepositoryURI = ""
			signedBy(r, strings.Replace(testWorkflow, "/o/r/", "/O/R/", 1))
		}},
		{name: "no source repository, workflow of another repository", change: func(r *release) {
			r.claims.SourceRepositoryURI = ""
			signedBy(r, otherWorkflow)
		}, wantErr: "not a workflow of"},
		{name: "no source repository, workflow repository only starts with the name", change: func(r *release) {
			r.claims.SourceRepositoryURI = ""
			signedBy(r, strings.Replace(testWorkflow, "/o/r/", "/o/r-extra/", 1))
		}, wantErr: "not a workflow of"},
		{name: "no source repository, another ID", change: func(r *release) {
			r.claims.SourceRepositoryURI = ""
			r.pins = []Pin{{Source: "a", RepositoryID: "1"}}
		}, wantErr: "different repository"},

		{name: "no ID under the same name", change: func(r *release) {
			r.claims.SourceRepositoryIdentifier = ""
			r.pins = []Pin{{Source: "a", RepositoryID: "922514152"}}
		}},
		{name: "no ID with a fingerprint", change: func(r *release) {
			r.claims.SourceRepositoryIdentifier = ""
			r.pins = []Pin{{Source: "a", Fingerprint: testFingerprint}}
		}, wantErr: "no usable repository ID"},
		{name: "renamed without a pin", change: func(r *release) { movedTo(r, "new/name") }, wantErr: "no pinned repository ID"},
		{name: "renamed with an ID", change: func(r *release) {
			movedTo(r, "new/name")
			r.pins = []Pin{{Source: "a", RepositoryID: "922514152"}}
		}, renamed: true},
		{name: "renamed with a fingerprint", change: func(r *release) {
			movedTo(r, "new/name")
			r.pins = []Pin{{Source: "a", Fingerprint: testFingerprint}}
		}, renamed: true},
		{name: "subpath not requested", change: func(r *release) { r.project = "github.com/o/r/tool" }, wantErr: "another project"},
		{name: "nested subpath", change: func(r *release) {
			r.requested, r.project = "github.com/O/r/crates/cli", "github.com/o/R/crates/cli"
		}},

		{name: "GitLab requested", change: func(r *release) { r.requested = "gitlab.com/o/r" }, wantErr: "only github.com"},
		{name: "GitLab signed", change: func(r *release) { r.project = "gitlab.com/o/r" }, wantErr: "only github.com"},
		{name: "domain project", change: func(r *release) { r.requested = "example.com" }, wantErr: "only github.com"},
		{name: "owner only", change: func(r *release) { r.requested = "github.com/o" }, wantErr: "does not name a repository"},
		{name: "URL requested", change: func(r *release) { r.requested = "https://github.com/o/r" }, wantErr: "invalid project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &release{requested: "github.com/o/r"}
			r.project, r.identity, r.claims = testRelease()
			tt.change(r)
			sha := strings.Repeat("0", 64)
			payload, err := json.Marshal(map[string]any{
				"_type":         statementType,
				"subject":       []any{map[string]any{"name": "a.tar.gz", "digest": map[string]any{"sha256": sha}}},
				"predicateType": releasePredicateType,
				"predicate": map[string]any{
					"project": r.project, "version": "1.0.0", "published_at": "2026-09-01T12:00:00Z",
					"identity":  r.identity,
					"artifacts": []any{map[string]any{"name": "a.tar.gz", "format": "tar.gz", "size": 1}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := AuthenticateRelease(&Verified{Payload: payload, Certificate: r.claims}, r.requested, r.pins...)
			if tt.wantErr != "" {
				if got != nil || err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, %v; want an error with %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Statement.Project != r.project || got.RepositoryID != r.claims.SourceRepositoryIdentifier || got.Renamed != tt.renamed {
				t.Errorf("release = %+v", got)
			}
		})
	}
}

func TestAuthenticateReleaseInvalidStatement(t *testing.T) {
	_, _, claims := testRelease()
	if r, err := AuthenticateRelease(&Verified{Payload: []byte("{}"), Certificate: claims}, "github.com/o/r"); err == nil || r != nil {
		t.Errorf("got %v, %v; want an error", r, err)
	}
}
