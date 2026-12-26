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
	"time"

	"github.com/Masterminds/semver/v3"
)

const listPredicateType = "https://packslip.dev/releases/v1"

// ListStatement is a structurally valid Packslip release list
// (https://packslip.dev/releases/v1). Evidence and extensions are checked but
// not kept.
type ListStatement struct {
	// Project is the project's name as the signer wrote it.
	Project     string
	GeneratedAt time.Time
	// ExpiresAt is when the list becomes invalid.
	ExpiresAt time.Time
	// Sequence never decreases from one list to the next.
	Sequence uint64
	// Latest is the version that the publisher recommends, or nil. It is the
	// version of an entry, which may be yanked.
	Latest   *semver.Version
	Identity Identity
	// Releases is in no particular order and may be empty.
	Releases []ListedRelease
}

// ListedRelease is an entry of a release list.
type ListedRelease struct {
	// Version is unique in the list, but another entry may differ only in
	// build metadata.
	Version *semver.Version
	// Tag is the publisher's own spelling of the version. It may be empty.
	Tag         string
	PublishedAt time.Time
	// URL is where the release bundle is, and SHA256 and SHA512 are the digests
	// that the bundle file must have. SHA512 may be empty.
	URL            string
	SHA256, SHA512 string
	// Yanked reports that the release was withdrawn and must not be selected.
	Yanked bool
	// StatusReason is the publisher's text, which may contain control
	// characters. It may be empty.
	StatusReason string
	// Security reports that the release fixes a vulnerability.
	Security bool
}

// ReleaseList is a release list whose signer may sign for the requested
// project.
type ReleaseList struct {
	Statement *ListStatement
	// RepositoryID is empty when the certificate does not record one.
	RepositoryID string
	// Renamed reports that the repository was renamed or transferred:
	// Statement.Project is its name at the time of signing.
	Renamed bool
}

// ListRecord is what to remember of an accepted release list, to compare the
// next one with. It is separate from the [TrustRecord] of the releases, which
// another workflow may sign.
type ListRecord struct {
	Signer   SignerRecord
	Sequence uint64
}

// ListRecord returns the record to remember once the list is accepted.
func (l *ReleaseList) ListRecord() ListRecord {
	s := l.Statement
	return ListRecord{
		Signer:   recordSigner(s.Project, s.Identity, l.RepositoryID),
		Sequence: s.Sequence,
	}
}

// CheckReleaseList checks the release list that a github.com project may
// publish. Call it even if the project has none, because a list that was
// accepted before must not disappear.
//
// v is the verified bundle of the list. It is nil only if the project is known
// to have no list, not if fetching or verifying it failed. last is the record
// of the last accepted list, or nil if none was accepted. The list must match
// every pin as in [AuthenticateRelease], and the repository ID of last.
//
// It returns an error for a list that is missing, expired, older than the last
// one or not signed for the project. Otherwise, changes says what a person must
// approve before the list is used or remembered. The result is nil without an
// error if there is no list and none was accepted before.
func CheckReleaseList(v *Verified, requested string, last *ListRecord, now time.Time, pins ...Pin) (list *ReleaseList, changes []string, err error) {
	if v == nil {
		if last != nil {
			return nil, nil, fmt.Errorf("packslip: %s no longer has the release list that it had before", requested)
		}
		return nil, nil, nil
	}
	s, err := parseListStatement(v.Payload)
	if err != nil {
		return nil, nil, err
	}
	if last != nil && last.Signer.RepositoryID != "" {
		pins = append([]Pin{{Source: "the last release list", RepositoryID: last.Signer.RepositoryID}}, pins...)
	}
	renamed, err := authenticate(v.Certificate, requested, s.Project, s.Identity, pins)
	if err != nil {
		return nil, nil, fmt.Errorf("packslip: release list: %w", err)
	}
	if !now.Before(s.ExpiresAt) {
		return nil, nil, fmt.Errorf("packslip: the release list of %s expired at %s", requested, s.ExpiresAt.UTC().Format(time.RFC3339))
	}
	list = &ReleaseList{Statement: s, RepositoryID: v.Certificate.SourceRepositoryIdentifier, Renamed: renamed}
	if last != nil {
		if s.Sequence < last.Sequence {
			return nil, nil, fmt.Errorf("packslip: the release list of %s is older than the last one: its sequence is %d, not at least %d", requested, s.Sequence, last.Sequence)
		}
		changes = last.Signer.Changes(list.ListRecord().Signer)
	}
	return list, changes, nil
}

// parseListStatement does for a release list what [ParseStatement] does for a
// release.
func parseListStatement(payload []byte) (*ListStatement, error) {
	r := &reader{err: checkDocument(payload)}
	s := r.listStatement(r.object(payload, "statement"))
	if r.err != nil {
		return nil, fmt.Errorf("packslip: invalid release list: %w", r.err)
	}
	return s, nil
}

func (r *reader) listStatement(o object) *ListStatement {
	// Unlike in a release statement, a subject may have no entry.
	p, subjects := r.envelope(o, listPredicateType)
	r.check(len(subjects) > 0, "subject is empty")

	s := &ListStatement{
		Project:     r.string(p, "project"),
		GeneratedAt: r.timestamp(p, "generated_at"),
		ExpiresAt:   r.timestamp(p, "expires_at"),
	}
	r.check(validProject(s.Project), "invalid project %q", s.Project)
	r.check(s.ExpiresAt.After(s.GeneratedAt), "expires_at is not after generated_at")
	r.required(p, "sequence", &s.Sequence)
	s.Identity = r.identity(p)
	r.extensions(p)

	r.check(p.has("releases"), "%s is missing", p.at("releases"))
	versions := map[string]bool{}
	for _, entry := range r.objects(p, "releases") {
		release := r.listedRelease(entry, subjects)
		version := r.string(entry, "version")
		r.check(!versions[version], "duplicate release %q", version)
		versions[version] = true
		s.Releases = append(s.Releases, release)
	}
	if p.hasValue("latest") {
		s.Latest = r.version(p, "latest")
		latest := r.string(p, "latest")
		r.check(versions[latest], "latest is %q, which is not in the list", latest)
	}
	return s
}

func (r *reader) listedRelease(o object, subjects map[string]digest) ListedRelease {
	l := ListedRelease{
		Version:     r.version(o, "version"),
		PublishedAt: r.timestamp(o, "published_at"),
		URL:         r.string(o, "packslip"),
	}
	d, ok := subjects[l.URL]
	r.check(ok, "%s: %q has no subject", o.at("packslip"), l.URL)
	l.SHA256, l.SHA512 = d.sha256, d.sha512
	l.Tag, _ = r.optional(o, "tag")
	status, ok := r.optional(o, "status")
	r.check(!ok || status == "yanked", "%s: unknown status %q", o.at("status"), status)
	l.Yanked = ok
	l.StatusReason, _ = r.optional(o, "status_reason")
	if o.has("security") {
		r.required(o, "security", &l.Security)
	}
	r.evidence(o)
	r.extensions(o)
	return l
}
