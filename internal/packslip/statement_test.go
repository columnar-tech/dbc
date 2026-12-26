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
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func readJSON(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
}

func TestStatementValidityVectors(t *testing.T) {
	var vectors struct {
		Cases []struct {
			Name      string          `json:"name"`
			Statement json.RawMessage `json:"statement"`
			Expect    string          `json:"expect"`
			Reason    string          `json:"reason"`
		} `json:"cases"`
	}
	readJSON(t, "testdata/statement-validity.json", &vectors)
	if len(vectors.Cases) != 59 {
		t.Fatalf("got %d cases, want 59", len(vectors.Cases))
	}
	for _, c := range vectors.Cases {
		t.Run(c.Name, func(t *testing.T) {
			s, err := ParseStatement(c.Statement)
			switch c.Expect {
			case "accept":
				if err != nil || s == nil {
					t.Fatalf("got %v, %v; want a statement (%s)", s, err, c.Reason)
				}
			case "reject":
				if err == nil || s != nil {
					t.Fatalf("got %v, %v; want an error (%s)", s, err, c.Reason)
				}
				t.Log(err)
			default:
				t.Fatalf("unknown expectation %q", c.Expect)
			}
		})
	}
}

// The payload of a real release.
func TestParseStatementRelease(t *testing.T) {
	var bundle struct {
		DSSE struct {
			Payload string `json:"payload"`
		} `json:"dsseEnvelope"`
	}
	readJSON(t, "../packslipverify/testdata/hk-v2.12.0-packslip.sigstore.json", &bundle)
	payload, err := base64.StdEncoding.DecodeString(bundle.DSSE.Payload)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseStatement(payload)
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != "github.com/jdx/hk" || s.Version.String() != "2.12.0" || s.PublishedAt.IsZero() {
		t.Errorf("release = %s %s %s", s.Project, s.Version, s.PublishedAt)
	}
	if s.Identity.Scheme != SchemeKeyless || s.Identity.Issuer != "https://token.actions.githubusercontent.com" ||
		!strings.HasPrefix(s.Identity.KeyID, "https://github.com/jdx/hk/.github/workflows/") {
		t.Errorf("identity = %+v", s.Identity)
	}
	if s.AttestedBy != AttestedByVendor || s.Source == nil || s.Source.Tag != "v2.12.0" {
		t.Errorf("attested by %q, source = %+v", s.AttestedBy, s.Source)
	}
	if len(s.Artifacts) == 0 {
		t.Fatal("no artifacts")
	}
	for _, a := range s.Artifacts {
		if a.Name == "" || a.Format == "" || a.Size <= 0 || len(a.SHA256) != 64 {
			t.Errorf("artifact = %+v", a)
		}
	}
}

const (
	testSHA256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testSHA512 = testSHA256 + testSHA256
	validJSON  = `{
  "_type": "https://in-toto.io/Statement/v1",
  "subject": [{"name": "d.tar.gz", "digest": {"sha256": "` + testSHA256 + `", "sha512": "` + testSHA512 + `"}}],
  "predicateType": "https://packslip.dev/release/v1",
  "predicate": {
    "project": "github.com/o/r/d",
    "version": "1.2.3-rc.1+b",
    "published_at": "2026-09-01T14:00:00+02:00",
    "source": {"repo": "https://github.com/o/r", "commit": "c", "tag": "d/v1.2.3"},
    "artifacts": [{
      "name": "d.tar.gz", "os": "linux", "arch": "x86_64", "libc": "gnu", "variant": "fips",
      "size": 5, "url": "https://example.com/d.tar.gz", "format": "tar.gz",
      "provenance": ["https://example.com/p"],
      "requires": {"os_min": "1", "glibc_min": "2.31", "libs": [], "bin": [{"name": "java", "min": "17"}]},
      "extensions": {"example.com": {"a": 1}}
    }],
    "identity": {"scheme": "sigstore-oidc", "key_id": "k", "issuer": "i", "pin_workflow": false},
    "attested_by": "repackager",
    "extensions": {"example.com": {"b": 2}}
  }
}`
)

func TestParseStatementFields(t *testing.T) {
	s, err := ParseStatement([]byte(validJSON))
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != "github.com/o/r/d" || s.Version.Original() != "1.2.3-rc.1+b" ||
		!s.PublishedAt.Equal(time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)) ||
		s.AttestedBy != AttestedByRepackager || string(s.Extensions["example.com"]) != `{"b": 2}` {
		t.Errorf("statement = %+v", s)
	}
	if *s.Source != (Source{Repo: "https://github.com/o/r", Commit: "c", Tag: "d/v1.2.3"}) {
		t.Errorf("source = %+v", s.Source)
	}
	if s.Identity != (Identity{Scheme: SchemeKeyless, KeyID: "k", Issuer: "i"}) {
		t.Errorf("identity = %+v", s.Identity)
	}
	a := s.Artifacts[0]
	if a.Name != "d.tar.gz" || a.OS != "linux" || a.Arch != "x86_64" || a.LibC != "gnu" || a.Variant != "fips" ||
		a.Format != "tar.gz" || a.Size != 5 || a.URL != "https://example.com/d.tar.gz" ||
		a.SHA256 != testSHA256 || a.SHA512 != testSHA512 ||
		len(a.Provenance) != 1 || string(a.Extensions["example.com"]) != `{"a": 1}` {
		t.Errorf("artifact = %+v", a)
	}
	q := a.Requires
	if q == nil || q.OSMin != "1" || q.GlibcMin != "2.31" || q.Libs == nil || len(q.Libs) != 0 ||
		len(q.Bin) != 1 || q.Bin[0] != (RequiredCommand{Name: "java", Min: "17"}) {
		t.Errorf("requires = %+v", q)
	}
}

// Cases that the conformance vectors leave out, mostly where encoding/json is
// more lenient than the specification or the reference implementation.
func TestParseStatementStrictness(t *testing.T) {
	for name, tc := range map[string]struct {
		old, new string
		wantErr  string // empty when the statement stays valid
	}{
		"key in another case is unknown":  {`"version": "1.2.3-rc.1+b"`, `"version": "1.2.3", "Version": 1`, ""},
		"key only in another case":        {`"version"`, `"Version"`, "predicate.version is missing"},
		"duplicate key":                   {`"version": "1.2.3-rc.1+b"`, `"version": "1.2.3", "version": "9.9.9"`, `duplicate key "version"`},
		"duplicate key in an extension":   {`{"b": 2}`, `{"b": [{"c": 1, "c": 2}]}`, `duplicate key "c"`},
		"same key in different objects":   {`{"b": 2}`, `{"b": [{"c": 1}, {"c": {"c": 2}}]}`, ""},
		"duplicate key in unknown data":   {`"key_id": "k"`, `"key_id": "k", "x": {"c": 1, "\u0063": 2}`, `duplicate key "c"`},
		"unread number beyond float64":    {`{"b": 2}`, `{"b": 1e400}`, ""},
		"minisign key ID":                 {`"scheme": "sigstore-oidc", "key_id": "k"`, `"scheme": "sigstore-key", "key_id": "5A0A0B8B9C6D7E1F"`, ""},
		"minisign key ID in lowercase":    {`"scheme": "sigstore-oidc", "key_id": "k"`, `"scheme": "sigstore-key", "key_id": "5a0a0b8b9c6d7e1f"`, ""},
		"minisign key ID too short":       {`"scheme": "sigstore-oidc", "key_id": "k"`, `"scheme": "sigstore-key", "key_id": "5A0A0B8B9C6D7E1"`, "invalid minisign key ID"},
		"minisign key ID not hexadecimal": {`"scheme": "sigstore-oidc", "key_id": "k"`, `"scheme": "sigstore-key", "key_id": "5A0A0B8B9C6D7E1G"`, "invalid minisign key ID"},
		"unpaired surrogate":              {`"key_id": "k"`, `"key_id": "\ud800"`, `unpaired surrogate \ud800`},
		"reversed surrogate pair":         {`"key_id": "k"`, `"key_id": "\uDC00\uD800"`, "unpaired surrogate"},
		"surrogate pair":                  {`"key_id": "k"`, `"key_id": "\ud83d\uDE00"`, ""},
		"escaped backslash before u":      {`"key_id": "k"`, `"key_id": "\\ud800"`, ""},
		"time with an escape":             {`"2026-09-01T`, `"2026-09-01\u0054`, ""},
		"time zone offset of 24 hours":    {`"published_at": "2026-09-01T14:00:00+02:00"`, `"published_at": "2026-09-01T12:00:00+24:00"`, "not an RFC 3339 time"},
		"time in lowercase":               {`"published_at": "2026-09-01T14:00:00+02:00"`, `"published_at": "2026-09-01t12:00:00z"`, ""},
		"time with a comma":               {`"published_at": "2026-09-01T14:00:00+02:00"`, `"published_at": "2026-09-01T12:00:00,5Z"`, "not an RFC 3339 time"},
		"time without an offset":          {`"published_at": "2026-09-01T14:00:00+02:00"`, `"published_at": "2026-09-01T12:00:00"`, "not an RFC 3339 time"},
		"null for a required value":       {`"1.2.3-rc.1+b"`, `null`, "predicate.version is null"},
		"null for an optional value":      {`"url": "https://example.com/d.tar.gz"`, `"url": null`, ""},
		"null for a list":                 {`["https://example.com/p"]`, `null`, "provenance is null"},
		"null in a list":                  {`["https://example.com/p"]`, `[null]`, "provenance[0] is null"},
		"empty optional token":            {`"arch": "x86_64"`, `"arch": ""`, "invalid token"},
		"negative size":                   {`"size": 5`, `"size": -1`, "size is negative"},
		"size beyond int64":               {`"size": 5`, `"size": 9223372036854775808`, "size"},
		"fractional size":                 {`"size": 5`, `"size": 5.5`, "size"},
		"missing size":                    {`"size": 5, `, ``, "size is missing"},
		"version with a leading v":        {`"1.2.3-rc.1+b"`, `"v1.2.3"`, "not a semantic version"},
		"uppercase digest":                {`{"sha256": "a`, `{"sha256": "A`, "not a lowercase SHA-256"},
		"digest followed by a newline":    {testSHA256 + `", "sha512"`, testSHA256 + `\n", "sha512"`, "not a lowercase SHA-256"},
		"empty sha512":                    {`"sha512": "` + testSHA512 + `"`, `"sha512": ""`, "not a lowercase SHA-512"},
		"project host only":               {`"github.com/o/r/d"`, `"example.com"`, ""},
		"project with a dot-dot segment":  {`"github.com/o/r/d"`, `"github.com/o/../d"`, "invalid project"},
		"project with a trailing newline": {`"github.com/o/r/d"`, `"github.com/o/r\n"`, "invalid project"},
		"project with an uppercase host":  {`"github.com/o/r/d"`, `"GitHub.com/o/r"`, "invalid project"},
		"empty extension key":             {`"example.com": {"b": 2}`, `"": {"b": 2}`, "empty key"},
		"subject that nothing uses":       {`"subject": [`, `"subject": [{"name": "x", "digest": {"sha256": "` + testSHA256 + `"}}, `, `subject "x"`},
		"trailing data":                   {"\"b\": 2}}\n  }\n}", "\"b\": 2}}\n  }\n} {}", "not valid JSON"},
		"invalid UTF-8":                   {`"key_id": "k"`, "\"key_id\": \"\xff\"", "not valid JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(validJSON, tc.old) != 1 {
				t.Fatalf("%q is not in the statement exactly once", tc.old)
			}
			s, err := ParseStatement([]byte(strings.Replace(validJSON, tc.old, tc.new, 1)))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if s != nil || err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("got %v, %v; want an error with %q", s, err, tc.wantErr)
			}
		})
	}
	for _, payload := range []string{"", "null", "[]", `"x"`, "{}"} {
		if s, err := ParseStatement([]byte(payload)); err == nil || s != nil {
			t.Errorf("ParseStatement(%q) = %v, %v; want an error", payload, s, err)
		}
	}
}

func TestParseStatementResources(t *testing.T) {
	const anchor = `"attested_by": "repackager"`
	for name, tc := range map[string]struct {
		resource string
		wantErr  string
	}{
		"unknown kind":             {`{"kind": "font", "archive": "a.ttf"}`, ""},
		"scoped to the artifact":   {`{"kind": "man", "archive": "d.1", "artifact": "d.tar.gz", "os": "linux"}`, ""},
		"scope does not fit":       {`{"kind": "man", "archive": "d.1", "artifact": "d.tar.gz", "os": "darwin"}`, "no artifact"},
		"no source":                {`{"kind": "man"}`, "exactly one of"},
		"two sources":              {`{"kind": "man", "archive": "d.1", "repo": "d.1"}`, "exactly one of"},
		"archive path escapes":     {`{"kind": "man", "archive": "../d.1"}`, "invalid path"},
		"absolute repo path":       {`{"kind": "man", "repo": "/d.1"}`, "invalid path"},
		"asset without a subject":  {`{"kind": "man", "asset": "d.1"}`, "has no subject"},
		"unknown executable":       {`{"kind": "man", "exec": ["d", "man"]}`, "not an executable"},
		"environment without exec": {`{"kind": "man", "archive": "d.1", "env": {"A": "b"}}`, "needs exec"},
		"url without an asset":     {`{"kind": "man", "archive": "d.1", "url": "https://example.com"}`, "needs asset"},
		"cli-spec without bin":     {`{"kind": "cli-spec", "archive": "d.kdl", "format": "usage"}`, "needs a format and an executable"},
		"skill without a name":     {`{"kind": "skill", "archive": "s"}`, "invalid name"},
		"app outside an archive":   {`{"kind": "app", "repo": "a.app"}`, "needs an archive source"},
		"sbom without a format":    {`{"kind": "sbom", "archive": "s.json"}`, "needs a format"},
	} {
		t.Run(name, func(t *testing.T) {
			payload := strings.Replace(validJSON, anchor, anchor+`, "resources": [`+tc.resource+`]`, 1)
			_, err := ParseStatement([]byte(payload))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
