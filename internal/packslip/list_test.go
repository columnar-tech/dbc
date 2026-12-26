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
	"strings"
	"testing"
	"time"
)

const (
	listWorkflow = "https://github.com/o/r/.github/workflows/list.yml@refs/heads/main"
	validList    = `{
  "_type": "https://in-toto.io/Statement/v1",
  "subject": [
    {"name": "https://example.com/2/p.json", "digest": {"sha256": "` + testSHA256 + `", "sha512": "` + testSHA512 + `"}},
    {"name": "https://example.com/1/p.json", "digest": {"sha256": "` + testSHA256 + `"}},
    {"name": "unlisted", "digest": {"sha256": "` + testSHA256 + `"}}
  ],
  "predicateType": "https://packslip.dev/releases/v1",
  "predicate": {
    "project": "github.com/o/r",
    "generated_at": "2026-09-01T12:00:00Z",
    "expires_at": "2026-10-01T14:00:00+02:00",
    "sequence": 42,
    "latest": "2.0.0+b",
    "identity": {"scheme": "sigstore-oidc", "key_id": "` + listWorkflow + `", "issuer": "` + GitHubIssuer + `"},
    "releases": [
      {"version": "2.0.0+b", "tag": "v2", "published_at": "2026-09-01T12:00:00Z",
       "packslip": "https://example.com/2/p.json", "security": true,
       "evidence": [{"kind": "scan"}], "extensions": {"example.com": 1}},
      {"version": "2.0.0", "published_at": "2026-08-20T12:00:00Z",
       "packslip": "https://example.com/1/p.json", "status": "yanked", "status_reason": "broken"}
    ],
    "extensions": {"example.org": 2}
  }
}`
)

func TestParseListStatementFields(t *testing.T) {
	s, err := parseListStatement([]byte(validList))
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != "github.com/o/r" || s.Sequence != 42 || s.Latest.Original() != "2.0.0+b" ||
		!s.GeneratedAt.Equal(time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)) ||
		!s.ExpiresAt.Equal(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("list = %+v", s)
	}
	if s.Identity != (Identity{Scheme: SchemeKeyless, KeyID: listWorkflow, Issuer: GitHubIssuer, PinWorkflow: true}) {
		t.Errorf("identity = %+v", s.Identity)
	}
	if len(s.Releases) != 2 {
		t.Fatalf("got %d releases, want 2", len(s.Releases))
	}
	a, b := s.Releases[0], s.Releases[1]
	if a.Version.Original() != "2.0.0+b" || a.Tag != "v2" || !a.PublishedAt.Equal(s.GeneratedAt) ||
		a.URL != "https://example.com/2/p.json" || a.SHA256 != testSHA256 || a.SHA512 != testSHA512 ||
		a.Yanked || a.StatusReason != "" || !a.Security {
		t.Errorf("first release = %+v", a)
	}
	if b.Version.Original() != "2.0.0" || b.Tag != "" || b.URL != "https://example.com/1/p.json" ||
		b.SHA256 != testSHA256 || b.SHA512 != "" || !b.Yanked || b.StatusReason != "broken" || b.Security {
		t.Errorf("second release = %+v", b)
	}
}

func TestParseListStatementRules(t *testing.T) {
	releases := validList[strings.Index(validList, `"releases": [`):strings.LastIndex(validList, `,
    "extensions"`)]
	subjects := validList[strings.Index(validList, `"subject": [`):strings.Index(validList, `,
  "predicateType"`)]
	for name, tc := range map[string]struct {
		old, new string
		wantErr  string // empty when the list stays valid
	}{
		"release statement":           {`dev/releases/v1`, `dev/release/v1`, "predicateType"},
		"no latest":                   {`"latest": "2.0.0+b",`, ``, ""},
		"null latest":                 {`"latest": "2.0.0+b"`, `"latest": null`, ""},
		"latest is yanked":            {`"latest": "2.0.0+b"`, `"latest": "2.0.0"`, ""},
		"latest is not listed":        {`"latest": "2.0.0+b"`, `"latest": "2.0.0+c"`, "not in the list"},
		"latest is a tag":             {`"latest": "2.0.0+b"`, `"latest": "v2"`, "not a semantic version"},
		"same version twice":          {`"version": "2.0.0"`, `"version": "2.0.0+b"`, `duplicate release "2.0.0+b"`},
		"version is not semantic":     {`"version": "2.0.0"`, `"version": "2.0"`, "not a semantic version"},
		"release without a subject":   {`"packslip": "https://example.com/1/p.json"`, `"packslip": "https://example.com/1/P.json"`, "has no subject"},
		"release without a URL":       {`"packslip": "https://example.com/1/p.json", `, ``, "packslip is missing"},
		"release without a time":      {`"published_at": "2026-08-20T12:00:00Z",`, ``, "published_at is missing"},
		"no subject":                  {subjects, `"subject": []`, "subject is empty"},
		"duplicate subject":           {`"name": "unlisted"`, `"name": "https://example.com/1/p.json"`, "duplicate subject"},
		"unlisted subject, no digest": {`"unlisted", "digest": {"sha256": "` + testSHA256 + `"}`, `"unlisted", "digest": {}`, "sha256 is missing"},
		"null releases":               {releases, `"releases": null`, "releases is null"},
		"missing releases":            {releases, `"x": 1`, "releases is missing"},
		"unknown status":              {`"status": "yanked"`, `"status": "withdrawn"`, `unknown status "withdrawn"`},
		"empty status":                {`"status": "yanked"`, `"status": ""`, "unknown status"},
		"null status":                 {`"status": "yanked"`, `"status": null`, ""},
		"null security":               {`"security": true`, `"security": null`, "security is null"},
		"security is a string":        {`"security": true`, `"security": "true"`, "security"},
		"evidence without a kind":     {`{"kind": "scan"}`, `{}`, "kind is missing"},
		"empty extension key":         {`"example.org"`, `""`, "empty key"},
		"empty extension key, entry":  {`"example.com": 1`, `"": 1`, "empty key"},
		"missing sequence":            {`"sequence": 42,`, ``, "sequence is missing"},
		"negative sequence":           {`"sequence": 42`, `"sequence": -1`, "sequence"},
		"fractional sequence":         {`"sequence": 42`, `"sequence": 1.5`, "sequence"},
		"largest sequence":            {`"sequence": 42`, `"sequence": 18446744073709551615`, ""},
		"sequence too large":          {`"sequence": 42`, `"sequence": 18446744073709551616`, "sequence"},
		"expires when generated":      {`"2026-10-01T14:00:00+02:00"`, `"2026-09-01T14:00:00+02:00"`, "expires_at is not after generated_at"},
		"invalid project":             {`"project": "github.com/o/r"`, `"project": "o/r"`, "invalid project"},
		"duplicate key":               {`"sequence": 42`, `"sequence": 42, "sequence": 43`, "duplicate key"},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(validList, tc.old) != 1 {
				t.Fatalf("%q is not in the list exactly once", tc.old)
			}
			s, err := parseListStatement([]byte(strings.Replace(validList, tc.old, tc.new, 1)))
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
}

// The list that the specification gives as an example of one without releases.
func TestParseListStatementWithoutReleases(t *testing.T) {
	s, err := parseListStatement([]byte(`{
  "_type": "https://in-toto.io/Statement/v1",
  "subject": [{"name": "_", "digest": {"sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}}],
  "predicateType": "https://packslip.dev/releases/v1",
  "predicate": {
    "project": "github.com/o/r", "generated_at": "2026-09-01T12:00:00Z", "expires_at": "2026-10-01T12:00:00Z",
    "sequence": 0, "identity": {"scheme": "sigstore-oidc", "key_id": "k", "issuer": "i"}, "releases": []
  }
}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Releases) != 0 || s.Latest != nil || s.Sequence != 0 {
		t.Errorf("list = %+v", s)
	}
}

func TestCheckReleaseList(t *testing.T) {
	type check struct {
		requested string
		payload   string
		claims    Claims
		last      *ListRecord
		now       time.Time
		pins      []Pin
	}
	accepted := func(c *check, sequence uint64) *ListRecord {
		c.last = &ListRecord{
			Signer:   SignerRecord{Project: "github.com/o/r", RepositoryID: "922514152", Identity: listWorkflow, PinWorkflow: true},
			Sequence: sequence,
		}
		return c.last
	}
	replace := func(c *check, old, new string) { c.payload = strings.ReplaceAll(c.payload, old, new) }
	signedBy := func(c *check, workflow string) {
		replace(c, listWorkflow, workflow)
		c.claims.SubjectAlternativeName = workflow
	}
	rename := func(c *check) {
		c.claims.SourceRepositoryURI = "https://github.com/new/name"
		signedBy(c, strings.Replace(listWorkflow, "/o/r/", "/new/name/", 1))
		replace(c, `"github.com/o/r"`, `"github.com/new/name"`)
	}
	expiry := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		change  func(c *check)
		renamed bool
		want    []string // part of each expected change
		wantErr string   // empty if the list is valid
	}{
		{name: "first list", change: func(*check) {}},
		{name: "same list again", change: func(c *check) { accepted(c, 42) }},
		{name: "newer list", change: func(c *check) { accepted(c, 41) }},
		{name: "older list", change: func(c *check) { accepted(c, 43) }, wantErr: "its sequence is 42, not at least 43"},
		{name: "just before it expires", change: func(c *check) { c.now = expiry.Add(-time.Nanosecond) }},
		{name: "expired", change: func(c *check) { c.now = expiry }, wantErr: "expired at 2026-10-01T12:00:00Z"},
		{name: "generated later than now", change: func(c *check) { c.now = expiry.AddDate(-1, 0, 0) }},
		{name: "invalid list", change: func(c *check) { c.payload = "{}" }, wantErr: "invalid release list"},

		{name: "another signer declared", change: func(c *check) { c.claims.SubjectAlternativeName = testWorkflow }, wantErr: "declares the signer"},
		{name: "key scheme", change: func(c *check) {
			replace(c, `"sigstore-oidc", "key_id": "`+listWorkflow+`"`, `"sigstore-key", "key_id": "5A0A0B8B9C6D7E1F"`)
		}, wantErr: `signing scheme "sigstore-key"`},
		{name: "another project", change: func(c *check) { c.requested = "github.com/o/r/tool" }, wantErr: "signed for another project"},
		{name: "another repository", change: func(c *check) { c.claims.SourceRepositoryURI = "https://github.com/evil/r" }, wantErr: "certificate is for the repository"},
		{name: "a pin differs", change: func(c *check) { c.pins = []Pin{{Source: "dbc.lock", RepositoryID: "1"}} }, wantErr: `dbc.lock pins "1"`},
		{name: "recreated repository", change: func(c *check) {
			accepted(c, 1).Signer.RepositoryID = "1"
		}, wantErr: `the last release list pins "1"`},
		{name: "a matching pin does not hide the last list's", change: func(c *check) {
			accepted(c, 1).Signer.RepositoryID = "1"
			c.pins = []Pin{{Source: "dbc.lock", RepositoryID: "922514152"}}
		}, wantErr: `the last release list pins "1"`},
		{name: "the last list's repository does not hide a pin that differs", change: func(c *check) {
			accepted(c, 1)
			c.pins = []Pin{{Source: "dbc.lock", RepositoryID: "1"}}
		}, wantErr: `dbc.lock pins "1"`},
		{name: "renamed", change: func(c *check) {
			accepted(c, 1)
			rename(c)
		}, renamed: true},
		{name: "renamed without a pin", change: rename, wantErr: "no pinned repository ID"},

		{name: "another workflow", change: func(c *check) {
			accepted(c, 1)
			signedBy(c, testWorkflow)
		}, want: []string{"signing workflow changed"}},
		{name: "pinning disabled", change: func(c *check) {
			accepted(c, 1)
			replace(c, `"scheme"`, `"pin_workflow": false, "scheme"`)
		}, want: []string{"no longer pins"}},
		{name: "repository ID lost", change: func(c *check) {
			accepted(c, 1)
			c.claims.SourceRepositoryIdentifier = ""
		}, want: []string{"no longer records the repository ID"}},
		{name: "older list by another workflow", change: func(c *check) {
			accepted(c, 43)
			signedBy(c, testWorkflow)
		}, wantErr: "older than the last one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &check{requested: "github.com/o/r", payload: validList, now: expiry.AddDate(0, 0, -7)}
			_, _, c.claims = testRelease()
			c.claims.SubjectAlternativeName = listWorkflow
			tt.change(c)
			list, changes, err := checkReleaseList(&Verified{Payload: []byte(c.payload), Certificate: c.claims}, c.requested, c.last, c.now, c.pins...)
			if tt.wantErr != "" {
				if list != nil || changes != nil || err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, %q, %v; want an error with %q", list, changes, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if list.Renamed != tt.renamed || list.RepositoryID != c.claims.SourceRepositoryIdentifier {
				t.Errorf("list = %+v", list)
			}
			if len(changes) != len(tt.want) {
				t.Fatalf("changes = %q, want %q", changes, tt.want)
			}
			for i := range changes {
				if !strings.Contains(changes[i], tt.want[i]) {
					t.Errorf("change %d = %q, want %q", i, changes[i], tt.want[i])
				}
			}
			// Once it is accepted, the same list needs no approval.
			record := list.ListRecord()
			if record.Sequence != 42 {
				t.Errorf("record = %+v", record)
			}
			if _, changes, err := checkReleaseList(&Verified{Payload: []byte(c.payload), Certificate: c.claims}, c.requested, &record, c.now); err != nil || len(changes) != 0 {
				t.Errorf("the accepted list again: %q, %v", changes, err)
			}
		})
	}
}

func TestCheckReleaseListMissing(t *testing.T) {
	if list, changes, err := checkReleaseList(nil, "github.com/o/r", nil, time.Now()); list != nil || changes != nil || err != nil {
		t.Errorf("no list before: got %v, %q, %v", list, changes, err)
	}
	// Even an accepted list with sequence 0 and nothing else to compare counts.
	list, changes, err := checkReleaseList(nil, "github.com/o/r", &ListRecord{}, time.Now())
	if list != nil || changes != nil || err == nil || !strings.Contains(err.Error(), "no longer has the release list") {
		t.Errorf("accepted before: got %v, %q, %v; want an error", list, changes, err)
	}
}
