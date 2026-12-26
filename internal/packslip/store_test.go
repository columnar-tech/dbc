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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var listTime = time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)

// signedRelease is a verified release bundle of repository, signed by its own
// workflow.
func signedRelease(t *testing.T, repository, id, workflow string) *Verified {
	t.Helper()
	uri := "https://github.com/" + repository
	signer := uri + "/.github/workflows/" + workflow + "@refs/tags/v1"
	payload, err := json.Marshal(map[string]any{
		"_type":         statementType,
		"subject":       []any{map[string]any{"name": "a.tar.gz", "digest": map[string]any{"sha256": testSHA256}}},
		"predicateType": releasePredicateType,
		"predicate": map[string]any{
			"project": "github.com/" + repository, "version": "1.0.0", "published_at": "2026-09-01T12:00:00Z",
			"identity": map[string]any{"scheme": SchemeKeyless, "key_id": signer, "issuer": GitHubIssuer},
			"artifacts": []any{map[string]any{
				"name": "a.tar.gz", "os": "linux", "format": "tar.gz", "size": 1, "provenance": []string{"https://example.com/p"},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Verified{Payload: payload, Certificate: Claims{
		Issuer: GitHubIssuer, SubjectAlternativeName: signer, SourceRepositoryURI: uri, SourceRepositoryIdentifier: id,
	}}
}

// signedList is a verified release list of repository without releases.
func signedList(t *testing.T, repository, id string, sequence uint64) *Verified {
	t.Helper()
	uri := "https://github.com/" + repository
	signer := uri + "/.github/workflows/list.yml@refs/heads/main"
	payload, err := json.Marshal(map[string]any{
		"_type":         statementType,
		"subject":       []any{map[string]any{"name": "_", "digest": map[string]any{"sha256": testSHA256}}},
		"predicateType": listPredicateType,
		"predicate": map[string]any{
			"project": "github.com/" + repository, "generated_at": "2026-09-01T12:00:00Z", "expires_at": "2026-10-01T12:00:00Z",
			"sequence": sequence, "releases": []any{},
			"identity": map[string]any{"scheme": SchemeKeyless, "key_id": signer, "issuer": GitHubIssuer},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Verified{Payload: payload, Certificate: Claims{
		Issuer: GitHubIssuer, SubjectAlternativeName: signer, SourceRepositoryURI: uri, SourceRepositoryIdentifier: id,
	}}
}

// testStore opens the same directory anew for every call, so that nothing is
// remembered outside the file.
type testStore struct {
	*testing.T
	dir string
}

func newTestStore(t *testing.T) testStore { return testStore{t, filepath.Join(t.TempDir(), "a", "b")} }

func (s testStore) content() string {
	s.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, "trust.json"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		s.Fatal(err)
	}
	return string(data)
}

// outcome fails unless err contains want, or is nil if want is empty. A refusal
// must leave the file as it was.
func (s testStore) outcome(before string, err error, want string) {
	s.Helper()
	if want == "" {
		if err != nil {
			s.Fatal(err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		s.Fatalf("err = %v, want %q", err, want)
	}
	if after := s.content(); after != before {
		s.Errorf("a refusal changed the store from\n%s\nto\n%s", before, after)
	}
}

func (s testStore) list(v *Verified, requested, wantErr string) *ReleaseList {
	s.Helper()
	before := s.content()
	list, err := NewStore(s.dir).AcceptReleaseList(context.Background(), v, requested, listTime)
	s.outcome(before, err, wantErr)
	if err != nil && list != nil {
		s.Errorf("got the list %+v with an error", list)
	}
	return list
}

func (s testStore) release(v *Verified, requested string, list *ReleaseList, wantErr string) {
	s.Helper()
	before := s.content()
	release, err := NewStore(s.dir).AcceptRelease(context.Background(), v, requested, list)
	s.outcome(before, err, wantErr)
	if (release == nil) != (err != nil) {
		s.Errorf("got %+v, %v", release, err)
	}
}

func (s testStore) forget(project string, want bool) {
	s.Helper()
	if got, err := NewStore(s.dir).Forget(context.Background(), project); err != nil || got != want {
		s.Fatalf("Forget(%s) = %t, %v; want %t", project, got, err, want)
	}
}

func TestStoreRemembersReleases(t *testing.T) {
	s := newTestStore(t)
	s.release(signedRelease(t, "o/r", "1", "release.yml"), "github.com/o/r", nil, "")
	s.release(signedRelease(t, "o/r", "1", "release.yml"), "github.com/O/R", nil, "")
	s.release(signedRelease(t, "o/r", "2", "release.yml"), "github.com/o/r", nil, `the last accepted release or list pins "1"`)
	s.release(signedRelease(t, "o/other", "3", "other.yml"), "github.com/o/other", nil, "")

	_, err := NewStore(s.dir).AcceptRelease(context.Background(), signedRelease(t, "o/r", "1", "other.yml"), "github.com/o/r", nil)
	var change *TrustChangeError
	if !errors.As(err, &change) || change.Project != "github.com/o/r" || len(change.Reasons) != 1 ||
		!strings.Contains(change.Reasons[0], "signing workflow changed") {
		t.Fatalf("err = %v, want a trust change", err)
	}

	s.forget("github.com/O/r", true)
	s.forget("github.com/o/r", false)
	s.release(signedRelease(t, "o/r", "2", "other.yml"), "github.com/o/r", nil, "")
	s.release(signedRelease(t, "o/other", "3", "release.yml"), "github.com/o/other", nil, "signing workflow changed")
}

func TestStoreRemembersReleaseLists(t *testing.T) {
	const project = "github.com/o/r"
	s := newTestStore(t)
	if list := s.list(nil, project, ""); list != nil {
		t.Errorf("list = %+v, want none", list)
	}
	if content := s.content(); content != "" {
		t.Errorf("stored %s for a project without a list", content)
	}
	s.list(signedList(t, "o/r", "1", 0), project, "")
	s.list(nil, project, "no longer has the release list")
	s.list(signedList(t, "o/r", "1", 1<<64-1), project, "")
	s.list(signedList(t, "o/r", "1", 1<<63), project, "older than the last one")

	// Releases and lists have their own workflows, but the same repository.
	list := s.list(signedList(t, "o/r", "1", 1<<64-1), project, "")
	s.release(signedRelease(t, "o/r", "2", "release.yml"), project, list, "different repository")
	s.release(signedRelease(t, "o/r", "1", "release.yml"), project, list, "")

	s = newTestStore(t)
	s.release(signedRelease(t, "o/r", "1", "release.yml"), project, nil, "")
	s.list(signedList(t, "o/r", "2", 1), project, "different repository")
	other := signedList(t, "o/r", "1", 1)
	s.list(other, project, "")
	other.Payload = []byte(strings.ReplaceAll(string(other.Payload), "list.yml", "other.yml"))
	other.Certificate.SubjectAlternativeName = strings.ReplaceAll(other.Certificate.SubjectAlternativeName, "list.yml", "other.yml")
	s.list(other, project, "less trustworthy than before")
}

func TestStorePins(t *testing.T) {
	s := NewStore(t.TempDir())
	pin := Pin{Source: "dbc.lock", RepositoryID: "9"}
	if _, err := s.AcceptReleaseList(context.Background(), signedList(t, "o/r", "1", 1), "github.com/o/r", listTime, pin); err == nil || !strings.Contains(err.Error(), "dbc.lock") {
		t.Errorf("list: err = %v, want a pin mismatch", err)
	}
	if _, err := s.AcceptRelease(context.Background(), signedRelease(t, "o/r", "1", "release.yml"), "github.com/o/r", nil, pin); err == nil || !strings.Contains(err.Error(), "dbc.lock") {
		t.Errorf("release: err = %v, want a pin mismatch", err)
	}
}

// A release must be accepted with the list that it was selected with.
func TestStoreListChangesDuringSelection(t *testing.T) {
	const project = "github.com/o/r"
	release := signedRelease(t, "o/r", "1", "release.yml")

	s := newTestStore(t)
	s.list(nil, project, "")
	list := s.list(signedList(t, "o/r", "1", 1), project, "")
	s.release(release, project, nil, "no longer has the release list")
	newer := s.list(signedList(t, "o/r", "1", 2), project, "")
	s.release(release, project, list, "changed while the release was selected")
	s.release(release, project, newer, "")
	s.forget(project, true)
	s.release(release, project, newer, "changed while the release was selected")
}

func TestStoreRename(t *testing.T) {
	const oldName, newName = "github.com/o/r", "github.com/new/name"
	renamedRelease := signedRelease(t, "new/name", "1", "release.yml")

	t.Run("requested under the old name", func(t *testing.T) {
		s := newTestStore(t)
		s.release(signedRelease(t, "o/r", "1", "release.yml"), oldName, nil, "")
		s.release(renamedRelease, oldName, nil, "")
		// Someone else takes the old name.
		s.release(signedRelease(t, "o/r", "2", "release.yml"), oldName, nil, "different repository")
	})
	t.Run("requested under the new name", func(t *testing.T) {
		s := newTestStore(t)
		s.release(signedRelease(t, "o/r", "1", "release.yml"), oldName, nil, "")
		s.release(signedRelease(t, "new/name", "1", "other.yml"), newName, nil, "signing workflow changed")
		s.release(renamedRelease, newName, nil, "")
		s.release(signedRelease(t, "new/name", "2", "release.yml"), newName, nil, "different repository")
		s.release(signedRelease(t, "o/r", "2", "release.yml"), oldName, nil, "different repository")
		s.forget(oldName, true)
		s.forget(newName, false)
	})
	t.Run("the same release under the new name", func(t *testing.T) {
		s := newTestStore(t)
		s.release(renamedRelease, newName, nil, "")
		s.forget(newName, true)
		s.release(signedRelease(t, "o/r", "1", "release.yml"), oldName, nil, "")
		s.release(renamedRelease, oldName, nil, "")
		before := s.content()
		s.release(renamedRelease, newName, nil, "")
		if s.content() == before {
			t.Error("the new name was not stored")
		}
	})
	t.Run("the list is missing under the new name", func(t *testing.T) {
		s := newTestStore(t)
		s.list(signedList(t, "o/r", "1", 5), oldName, "")
		// Nothing shows yet that this is the same repository.
		s.list(nil, newName, "")
		s.release(renamedRelease, newName, nil, "no longer has the release list")
		s.list(signedList(t, "new/name", "1", 4), newName, "older than the last one")
		s.release(renamedRelease, newName, s.list(signedList(t, "new/name", "1", 5), newName, ""), "")
		s.list(nil, newName, "no longer has the release list")
	})
	// The bundle is genuine, but nothing connects its repository with the
	// requested name.
	t.Run("a known project under an unrelated name", func(t *testing.T) {
		s := newTestStore(t)
		s.release(signedRelease(t, "o/r", "1", "release.yml"), oldName, nil, "")
		s.release(signedRelease(t, "o/r", "1", "release.yml"), "github.com/evil/r", nil, "another project")
		s.list(signedList(t, "o/r", "1", 1), "github.com/evil/r", "another project")
	})
	t.Run("both names are known separately", func(t *testing.T) {
		s := newTestStore(t)
		s.release(signedRelease(t, "o/r", "1", "release.yml"), oldName, nil, "")
		s.release(signedRelease(t, "new/name", "", "release.yml"), newName, nil, "")
		s.release(renamedRelease, newName, nil, "remembered separately")
		s.forget(newName, true)
		s.release(renamedRelease, newName, nil, "")
	})
}

func TestStoreSubpaths(t *testing.T) {
	s := newTestStore(t)
	tool := func(name, workflow string) *Verified {
		v := signedRelease(t, "o/r", "1", workflow)
		v.Payload = []byte(strings.Replace(string(v.Payload), `"github.com/o/r"`, `"github.com/o/r/`+name+`"`, 1))
		return v
	}
	s.release(tool("a", "a.yml"), "github.com/o/r/a", nil, "")
	s.release(tool("A", "b.yml"), "github.com/o/r/A", nil, "")
	s.release(signedRelease(t, "o/r", "1", "release.yml"), "github.com/o/r", nil, "")
	s.release(tool("a", "b.yml"), "github.com/o/r/a", nil, "signing workflow changed")
	s.forget("github.com/o/r", true)
	s.release(tool("a", "b.yml"), "github.com/o/r/a", nil, "signing workflow changed")
}

func TestStoreUnsupportedProject(t *testing.T) {
	s := newTestStore(t)
	s.list(nil, "example.com", "only github.com")
	s.release(signedRelease(t, "o/r", "1", "release.yml"), "gitlab.com/o/r", nil, "only github.com")
	if _, err := NewStore(s.dir).Forget(context.Background(), "o/r"); err == nil || !strings.Contains(err.Error(), "invalid project") {
		t.Errorf("Forget: err = %v", err)
	}
}

func TestStoreConcurrentUse(t *testing.T) {
	const projects = 8
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range projects {
		name := fmt.Sprintf("o/r%d", i)
		v := signedRelease(t, name, fmt.Sprint(i+1), "release.yml")
		wg.Go(func() {
			if _, err := NewStore(dir).AcceptRelease(context.Background(), v, "github.com/"+name, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for i := range projects {
		if found, err := NewStore(dir).Forget(context.Background(), fmt.Sprintf("github.com/o/r%d", i)); err != nil || !found {
			t.Errorf("project %d: %t, %v", i, found, err)
		}
	}
}

func TestStoreFile(t *testing.T) {
	s := newTestStore(t)
	list := s.list(signedList(t, "o/r", "1", 7), "github.com/o/r", "")
	s.release(signedRelease(t, "o/r", "1", "release.yml"), "github.com/o/r", list, "")
	if got := s.content(); got != validStore {
		t.Errorf("stored\n%s\nwant\n%s", got, validStore)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{s.dir: 0o700, filepath.Join(s.dir, "trust.json"): 0o600} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
				t.Errorf("%s: %v, %v; want %v", path, info, err, want)
			}
		}
	}
	doc, err := parseStore([]byte(validStore))
	if err != nil {
		t.Fatal(err)
	}
	h := doc.Projects[0]
	if want := []string{"github.com/o/r"}; !reflect.DeepEqual(h.Names, want) || h.List.Sequence != 7 || !h.List.Signer.PinWorkflow ||
		!reflect.DeepEqual(h.Release.Provenance, []BuildProvenance{{OS: "linux", Links: []int{1}}}) {
		t.Errorf("read %+v", h)
	}
}

const validStore = `{
  "version": 1,
  "projects": [
    {
      "names": [
        "github.com/o/r"
      ],
      "release": {
        "signer": {
          "project": "github.com/o/r",
          "repository_id": "1",
          "identity": "https://github.com/o/r/.github/workflows/release.yml@refs/tags/v1",
          "pin_workflow": true
        },
        "attested_by": "vendor",
        "provenance": [
          {
            "os": "linux",
            "arch": "",
            "libc": "",
            "variant": "",
            "links": [
              1
            ]
          }
        ]
      },
      "list": {
        "signer": {
          "project": "github.com/o/r",
          "repository_id": "1",
          "identity": "https://github.com/o/r/.github/workflows/list.yml@refs/heads/main",
          "pin_workflow": true
        },
        "sequence": 7
      }
    }
  ]
}
`

func TestStoreInvalidFile(t *testing.T) {
	const (
		names  = "\"names\": [\n        \"github.com/o/r\"\n      ]"
		listID = `"repository_id": "1",
          "identity": "https://github.com/o/r/.github/workflows/list.yml`
		listProject = `"project": "github.com/o/r",
          ` + listID
		links = "[\n              1\n            ]"
	)
	builds := validStore[strings.Index(validStore, `"provenance"`):strings.Index(validStore, "\n      },\n      \"list\"")]
	second := func(name, id string) string {
		return "\"projects\": [\n" + `{"names": ["` + name + `"], "release": null, "list": {"sequence": 1, "signer":
			{"project": "` + name + `", "repository_id": "` + id + `", "identity": "x", "pin_workflow": true}}},`
	}
	for name, tc := range map[string]struct {
		old, new string
		wantErr  string // empty when the file stays valid
	}{
		"missing version":              {`"version": 1,`, ``, "store.version is missing"},
		"newer version":                {`"version": 1`, `"version": 2`, "version 2 is not supported"},
		"unknown member":               {`"version": 1`, `"version": 1, "x": 1`, "store.x is unknown"},
		"unknown member of a record":   {`"sequence": 7`, `"sequence": 7, "x": 1`, "list.x is unknown"},
		"duplicate member":             {`"sequence": 7`, `"sequence": 7, "sequence": 1`, "duplicate key"},
		"member in another case":       {`"sequence"`, `"Sequence"`, "sequence is missing"},
		"missing list":                 {`"list": {`, `"lost": {`, "list is missing"},
		"sequence is null":             {`"sequence": 7`, `"sequence": null`, "sequence is null"},
		"missing links":                {`"links"`, `"link"`, "links is missing"},
		"links are empty":              {links, `[]`, "links is empty"},
		"no builds":                    {builds, `"provenance": []`, "provenance is empty"},
		"links are negative":           {links, `[-1]`, "descending"},
		"links ascend":                 {links, `[1, 2]`, "descending"},
		"unknown attester":             {`"vendor"`, `"Vendor"`, "unknown value"},
		"no names":                     {names, `"names": []`, "names is empty"},
		"name in uppercase":            {names, `"names": ["github.com/O/r"]`, "invalid name"},
		"name twice":                   {names, `"names": ["github.com/o/r", "github.com/o/r"]`, "listed twice"},
		"several names":                {names, `"names": ["github.com/o/r", "github.com/new/name"]`, ""},
		"names of different tools":     {names, `"names": ["github.com/o/r", "github.com/o/r/tool"]`, "different subpaths"},
		"records of different tools":   {listProject, strings.Replace(listProject, `o/r"`, `o/r/tool"`, 1), "another subpath"},
		"records of different IDs":     {listID, strings.Replace(listID, `"1"`, `"2"`, 1), "different repository IDs"},
		"one record without an ID":     {listID, strings.Replace(listID, `"1"`, `""`, 1), ""},
		"record of an invalid project": {listProject, strings.Replace(listProject, "github.com/o/r", "o/r", 1), "invalid project"},
		"another project":              {"\"projects\": [", second("github.com/o/other", "2"), ""},
		"project twice":                {"\"projects\": [", second("github.com/o/r", "2"), "listed twice"},
		"repository twice":             {"\"projects\": [", second("github.com/o/other", "1"), "listed twice"},
		"another tool of a repository": {"\"projects\": [", second("github.com/o/r/tool", "1"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(validStore, tc.old) != 1 {
				t.Fatalf("%q is not in the file exactly once", tc.old)
			}
			_, err := parseStore([]byte(strings.Replace(validStore, tc.old, tc.new, 1)))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
	// pin_workflow must not turn into false.
	for _, content := range []string{"", "null", "{}", `{"version": 1}`, `{"version": 1, "projects": null}`, validStore[:200],
		strings.ReplaceAll(validStore, `"pin_workflow"`, `"pinworkflow"`), strings.ReplaceAll(validStore, `true`, `null`),
		`{"version": 1, "projects": [{"names": ["github.com/o/r"], "release": null, "list": null}]}`} {
		s := newTestStore(t)
		if err := os.MkdirAll(s.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.dir, "trust.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		s.release(signedRelease(t, "o/r", "1", "release.yml"), "github.com/o/r", nil, "invalid trust store "+s.dir)
		s.list(nil, "github.com/o/r", "invalid trust store")
		if _, err := NewStore(s.dir).Forget(context.Background(), "github.com/o/r"); err == nil {
			t.Error("Forget accepted an invalid store")
		}
	}
}
