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
	"fmt"
	"regexp"
	"slices"
)

// SignerRecord is what to remember of the signer of an accepted release or
// release list. The signing scheme and the issuer are not part of it because
// only one of each is accepted.
type SignerRecord struct {
	// Project is the project's name at the time of signing.
	Project string `json:"project"`
	// RepositoryID is empty when the certificate did not record one.
	RepositoryID string `json:"repository_id"`
	// Identity is the certificate's identity, a workflow URI with its ref.
	Identity string `json:"identity"`
	// PinWorkflow is false when the publisher asked consumers to pin the
	// repository rather than the signing workflow.
	PinWorkflow bool `json:"pin_workflow"`
}

// TrustRecord is what to remember of an accepted release, to compare the next
// one with.
type TrustRecord struct {
	Signer     SignerRecord      `json:"signer"`
	AttestedBy string            `json:"attested_by"`
	Provenance []BuildProvenance `json:"provenance"`
}

// BuildProvenance counts the provenance links of one build, which is every
// artifact for the same platform and variant, whatever its format.
type BuildProvenance struct {
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	LibC    string `json:"libc"`
	Variant string `json:"variant"`
	// Links has the number of distinct URLs of each artifact, largest first.
	Links []int `json:"links"`
}

// TrustRecord returns the record to remember once the release is accepted.
func (r *Release) TrustRecord() TrustRecord {
	s := r.Statement
	return TrustRecord{
		Signer:     recordSigner(s.Project, s.Identity, r.RepositoryID),
		AttestedBy: s.AttestedBy,
		Provenance: countProvenance(s.Artifacts),
	}
}

func recordSigner(project string, id Identity, repositoryID string) SignerRecord {
	return SignerRecord{Project: project, RepositoryID: repositoryID, Identity: id.KeyID, PinWorkflow: id.PinWorkflow}
}

// Changes compares the last accepted release with the next one and says what
// about the next one a person must approve before it is accepted. It returns
// nothing when the next release is at least as trustworthy.
func (last TrustRecord) Changes(next TrustRecord) []string {
	changes := last.Signer.Changes(next.Signer)
	if last.AttestedBy == AttestedByVendor && next.AttestedBy != AttestedByVendor {
		changes = append(changes, fmt.Sprintf("the release is attested by a %s instead of the vendor", next.AttestedBy))
	}
	if droppedProvenance(last.Provenance, next.Provenance) {
		changes = append(changes, "the release has fewer build provenance links")
	}
	return changes
}

// Changes does for a signer what [TrustRecord.Changes] does for a release.
func (last SignerRecord) Changes(next SignerRecord) []string {
	var changes []string
	add := func(format string, args ...any) { changes = append(changes, fmt.Sprintf(format, args...)) }

	byID := last.RepositoryID != "" && next.RepositoryID != ""
	switch {
	case byID && last.RepositoryID != next.RepositoryID:
		add("the repository ID changed from %q to %q", last.RepositoryID, next.RepositoryID)
	case !sameProject(last.Project, next.Project, byID):
		add("the project changed from %s to %s", last.Project, next.Project)
	case last.RepositoryID != "" && next.RepositoryID == "":
		add("the certificate no longer records the repository ID %q", last.RepositoryID)
	}

	before, after := parseSigner(last), parseSigner(next)
	if next.PinWorkflow {
		if before != after {
			add("the signing workflow changed from %q to %q", last.Identity, next.Identity)
		}
	} else {
		// Without IDs, the workflow's repository still has to be the same.
		if !byID && before.repository != after.repository {
			add("the signing workflow's repository changed: %q to %q", last.Identity, next.Identity)
		}
		if last.PinWorkflow {
			add("the publisher no longer pins the signing workflow")
		}
	}
	return changes
}

// sameProject compares two project names. When repository IDs show that the
// repository is the same, only the subpaths have to match.
func sameProject(a, b string, byID bool) bool {
	x, errX := parseGitHubProject(a)
	y, errY := parseGitHubProject(b)
	return errX == nil && errY == nil && x.subpath == y.subpath &&
		(byID || lowerASCII(x.repository) == lowerASCII(y.repository))
}

// signer is a signing workflow in a form that can be compared between
// releases of the same repository.
type signer struct {
	// repository is empty for a workflow of the project's own repository, so
	// that it stays the same when that repository is renamed.
	repository string
	workflow   string
}

var (
	signerURI = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/(.+)$`)
	// Both a file name and a ref can contain @, but a file name has no slash.
	// The ref is therefore what follows the only @refs/ after a file name, or
	// a commit at the end.
	workflowRef = regexp.MustCompile(`^(\.github/workflows/[^/]+\.ya?ml)@(?:refs/.+|[0-9a-f]{40}|[0-9a-f]{64})$`)
)

func parseSigner(r SignerRecord) signer {
	uri := signerURI.FindStringSubmatch(r.Identity)
	if uri == nil {
		return signer{repository: r.Identity}
	}
	s := signer{repository: lowerASCII(uri[1]), workflow: uri[2]}
	// An unknown kind of ref stays part of the workflow.
	if m := workflowRef.FindStringSubmatch(s.workflow); m != nil {
		s.workflow = m[1]
	}
	// A workflow under the project's old name is not its own: another repository
	// may have taken that name, and the certificate has no ID for the workflow's
	// repository.
	if p, err := parseGitHubProject(r.Project); err == nil && lowerASCII(p.repository) == s.repository {
		s.repository = ""
	}
	return s
}

func (b BuildProvenance) sameBuild(o BuildProvenance) bool {
	return b.OS == o.OS && b.Arch == o.Arch && b.LibC == o.LibC && b.Variant == o.Variant
}

func countProvenance(artifacts []Artifact) []BuildProvenance {
	builds := []BuildProvenance{}
	for _, a := range artifacts {
		build := BuildProvenance{OS: a.OS, Arch: a.Arch, LibC: a.LibC, Variant: a.Variant}
		i := slices.IndexFunc(builds, build.sameBuild)
		if i < 0 {
			i = len(builds)
			builds = append(builds, build)
		}
		urls := map[string]bool{}
		for _, url := range a.Provenance {
			urls[url] = true
		}
		builds[i].Links = append(builds[i].Links, len(urls))
	}
	for _, b := range builds {
		slices.Sort(b.Links)
		slices.Reverse(b.Links)
	}
	return builds
}

// droppedProvenance compares the builds that both releases offer. A release
// that offers none of the builds that had links has dropped them too.
func droppedProvenance(last, next []BuildProvenance) bool {
	hadLinks, keptBuild := false, false
	for _, before := range last {
		linked := slices.ContainsFunc(before.Links, func(n int) bool { return n > 0 })
		hadLinks = hadLinks || linked
		i := slices.IndexFunc(next, before.sameBuild)
		if i < 0 {
			continue
		}
		keptBuild = keptBuild || linked
		after := next[i].Links
		for j := range min(len(before.Links), len(after)) {
			if after[j] < before.Links[j] {
				return true
			}
		}
	}
	return hadLinks && !keptBuild
}
