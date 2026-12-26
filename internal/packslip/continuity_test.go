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
	"reflect"
	"strings"
	"testing"
)

func TestTrustRecordChanges(t *testing.T) {
	const (
		workflow = "https://github.com/o/r/.github/workflows/release.yml"
		shared   = "https://github.com/shared/ci/.github/workflows/release.yml"
	)
	commit1, commit2 := strings.Repeat("1", 40), strings.Repeat("2", 40)
	record := func(edit func(r *TrustRecord)) TrustRecord {
		r := TrustRecord{
			Signer: SignerRecord{
				Project: "github.com/o/r", RepositoryID: "1", Identity: workflow + "@refs/tags/v1", PinWorkflow: true,
			},
			AttestedBy: AttestedByVendor,
		}
		if edit != nil {
			edit(&r)
		}
		return r
	}
	signer := func(s string) func(r *TrustRecord) { return func(r *TrustRecord) { r.Signer.Identity = s } }
	noID := func(s string) func(r *TrustRecord) {
		return func(r *TrustRecord) { r.Signer.RepositoryID, r.Signer.Identity = "", s }
	}
	unpinned := func(id, s string) func(r *TrustRecord) {
		return func(r *TrustRecord) { r.Signer.RepositoryID, r.Signer.Identity, r.Signer.PinWorkflow = id, s, false }
	}
	moved := func(s string) func(r *TrustRecord) {
		return func(r *TrustRecord) { r.Signer.Project, r.Signer.Identity = "github.com/new/name", s }
	}
	links := func(b ...BuildProvenance) func(r *TrustRecord) {
		return func(r *TrustRecord) { r.Provenance = b }
	}
	linux := func(n ...int) BuildProvenance { return BuildProvenance{OS: "linux", Arch: "x64", Links: n} }
	musl := func(n ...int) BuildProvenance {
		return BuildProvenance{OS: "linux", Arch: "x64", LibC: "musl", Links: n}
	}

	tests := []struct {
		name       string
		last, next func(r *TrustRecord)
		want       []string // part of each expected change
	}{
		{name: "same workflow, new tag", next: signer(workflow + "@refs/tags/v2")},
		{name: "ref with @", next: signer(workflow + "@refs/tags/x.yml@2")},
		{name: "ref is a commit", last: signer(workflow + "@" + commit1), next: signer(workflow + "@" + commit2)},
		{name: "unknown kind of ref", last: signer(workflow + "@v1"), next: signer(workflow + "@v2"), want: []string{"signing workflow changed"}},
		{name: "repository in another case", next: signer("https://github.com/O/R/.github/workflows/release.yml@refs/tags/v2")},
		{name: "another workflow", next: signer("https://github.com/o/r/.github/workflows/other.yml@refs/tags/v2"), want: []string{"signing workflow changed"}},
		{name: "workflow in another case", next: signer("https://github.com/o/r/.github/workflows/Release.yml@refs/tags/v2"), want: []string{"signing workflow changed"}},
		{name: "workflow name with @", last: signer("https://github.com/o/r/.github/workflows/a@b.yml@refs/tags/v1"),
			next: signer("https://github.com/o/r/.github/workflows/a@c.yml@refs/tags/v1"), want: []string{"signing workflow changed"}},
		{name: "workflow name with an extension before @, new tag", last: signer(workflow + "@other.yml@refs/tags/v1"), next: signer(workflow + "@other.yml@refs/tags/v2")},
		{name: "workflow name continues after an extension", next: signer(workflow + "@other.yml@refs/tags/v2"), want: []string{"signing workflow changed"}},
		{name: "workflow name continues after an extension, commit", last: signer(workflow + "@" + commit1),
			next: signer(workflow + "@other.yml@" + commit1), want: []string{"signing workflow changed"}},
		{name: "workflow name contains a commit", last: signer(workflow + "@" + commit1),
			next: signer(workflow + "@" + commit1 + ".yml@refs/tags/v1"), want: []string{"signing workflow changed"}},
		{name: "own to shared workflow", next: signer(shared + "@refs/heads/main"), want: []string{"signing workflow changed"}},
		{name: "shared to own workflow", last: signer(shared + "@refs/heads/main"), want: []string{"signing workflow changed"}},
		{name: "same shared workflow", last: signer(shared + "@refs/tags/v1"), next: signer(shared + "@refs/tags/v2")},
		{name: "not a workflow file", last: signer("someone@example.com"), next: signer("other@example.com"), want: []string{"signing workflow changed"}},
		{name: "same signer that is not a workflow file", last: signer("someone@example.com"), next: signer("someone@example.com")},

		{name: "renamed, own workflow", next: moved("https://github.com/new/name/.github/workflows/release.yml@refs/tags/v2")},
		{name: "renamed, workflow still under the old name", next: moved(workflow + "@refs/tags/v2"), want: []string{"signing workflow changed"}},
		{name: "renamed without IDs", last: noID(workflow + "@refs/tags/v1"), next: func(r *TrustRecord) {
			moved("https://github.com/new/name/.github/workflows/release.yml@refs/tags/v2")(r)
			r.Signer.RepositoryID = ""
		}, want: []string{"project changed"}},
		{name: "another tool", next: func(r *TrustRecord) { r.Signer.Project = "github.com/o/r/tool" }, want: []string{"project changed"}},
		{name: "another repository ID", next: func(r *TrustRecord) { r.Signer.RepositoryID = "2" }, want: []string{"repository ID changed"}},
		{name: "ID lost", next: noID(workflow + "@refs/tags/v2"), want: []string{"no longer records the repository ID"}},
		{name: "ID added", last: noID(workflow + "@refs/tags/v0")},
		{name: "ID added, another workflow", last: noID(shared + "@refs/tags/v0"), want: []string{"signing workflow changed"}},

		{name: "pinning disabled", next: unpinned("1", shared+"@refs/tags/v2"), want: []string{"no longer pins"}},
		{name: "still unpinned, another workflow", last: unpinned("1", workflow+"@refs/tags/v1"), next: unpinned("1", shared+"@refs/tags/v2")},
		{name: "unpinned without IDs, another file", last: unpinned("", workflow+"@refs/tags/v1"),
			next: unpinned("", "https://github.com/o/r/.github/workflows/other.yml@refs/tags/v2")},
		{name: "unpinned without IDs, another workflow repository", last: unpinned("", workflow+"@refs/tags/v1"),
			next: unpinned("", shared+"@refs/tags/v2"), want: []string{"workflow's repository changed"}},
		{name: "unpinned without IDs, unknown kind of ref", last: unpinned("", workflow+"@v1"), next: unpinned("", workflow+"@v2")},
		{name: "unpinned without IDs, unknown kind of ref in another repository", last: unpinned("", workflow+"@v1"),
			next: unpinned("", shared+"@v1"), want: []string{"workflow's repository changed"}},
		{name: "pinning resumed", last: unpinned("1", workflow+"@refs/tags/v1")},
		{name: "pinning resumed, another workflow", last: unpinned("1", shared+"@refs/tags/v1"), want: []string{"signing workflow changed"}},

		{name: "vendor to repackager", next: func(r *TrustRecord) { r.AttestedBy = AttestedByRepackager }, want: []string{"attested by a repackager"}},
		{name: "repackager to vendor", last: func(r *TrustRecord) { r.AttestedBy = AttestedByRepackager }},

		{name: "provenance added", last: links(linux(0)), next: links(linux(1))},
		{name: "format dropped", last: links(linux(2, 2)), next: links(linux(2))},
		{name: "fewer links in one format", last: links(linux(2, 2)), next: links(linux(2, 1)), want: []string{"fewer build provenance"}},
		{name: "format with most links dropped", last: links(linux(2, 1)), next: links(linux(1)), want: []string{"fewer build provenance"}},
		{name: "format without links added", last: links(linux(1)), next: links(linux(1, 0))},
		{name: "one linked build dropped", last: links(linux(1), musl(1)), next: links(musl(1))},
		{name: "every linked build dropped", last: links(linux(1), musl(0)), next: links(musl(0)), want: []string{"fewer build provenance"}},
		{name: "unlinked build dropped", last: links(linux(0)), next: links(musl(0))},

		{name: "several changes", next: func(r *TrustRecord) {
			r.Signer.PinWorkflow, r.AttestedBy = false, AttestedByRepackager
		}, want: []string{"no longer pins", "attested by a repackager"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := record(tt.last).Changes(record(tt.next))
			if len(got) != len(tt.want) {
				t.Fatalf("changes = %q, want %q", got, tt.want)
			}
			for i := range got {
				if !strings.Contains(got[i], tt.want[i]) {
					t.Errorf("change %d = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestReleaseTrustRecord(t *testing.T) {
	r := &Release{RepositoryID: "1", Statement: &Statement{
		Project: "github.com/o/r", AttestedBy: AttestedByVendor,
		Identity: Identity{Scheme: SchemeKeyless, KeyID: testWorkflow, Issuer: GitHubIssuer, PinWorkflow: true},
		Artifacts: []Artifact{
			{OS: "linux", Arch: "x64", Format: "zip", Provenance: []string{"a", "a"}},
			{OS: "linux", Arch: "x64", LibC: "musl", Format: "zip"},
			{OS: "linux", Arch: "x64", Format: "tar.gz", Provenance: []string{"a", "b"}},
		},
	}}
	want := TrustRecord{
		Signer:     SignerRecord{Project: "github.com/o/r", RepositoryID: "1", Identity: testWorkflow, PinWorkflow: true},
		AttestedBy: AttestedByVendor,
		Provenance: []BuildProvenance{
			{OS: "linux", Arch: "x64", Links: []int{2, 1}},
			{OS: "linux", Arch: "x64", LibC: "musl", Links: []int{0}},
		},
	}
	if got := r.TrustRecord(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
