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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/columnar-tech/dbc/internal/atomicfile"
	"github.com/columnar-tech/dbc/internal/fslock"
)

const (
	storeVersion     = 1
	storeLockTimeout = 10 * time.Second
)

// Store remembers the last release and release list that were accepted from
// each project, and refuses the next ones if they are less trustworthy. A
// signature alone does not show that a repository was replaced by another one
// of the same name, that another workflow signs now, or that a release list is
// old or was removed.
//
// The first release and list of a project are trusted, like the first key of
// an SSH host.
type Store struct{ path string }

// NewStore returns the store in dir, which is created when something is
// stored. It must not be a cache directory: a project that is forgotten is
// trusted anew.
func NewStore(dir string) *Store { return &Store{path: filepath.Join(dir, "trust.json")} }

// TrustChangeError reports that a release or release list is less trustworthy
// than the last one. A person who confirmed the reasons with the publisher can
// forget the project to start over. That drops all protection by its history,
// not only for these reasons.
type TrustChangeError struct {
	Project string
	Reasons []string
}

func (e *TrustChangeError) Error() string {
	return fmt.Sprintf("packslip: %s is less trustworthy than before: %s", e.Project, strings.Join(e.Reasons, "; "))
}

// AcceptReleaseList checks the release list that a github.com project may
// publish and remembers it. Call it before selecting a release, even if the
// project has no list, because a list that was accepted before must not
// disappear.
//
// v is the verified bundle of the list. It is nil only if the project is known
// to have no list, not if fetching or verifying it failed. The result is nil
// without an error if there is no list and none was accepted before.
//
// The list must match every pin as in [AuthenticateRelease].
func (s *Store) AcceptReleaseList(ctx context.Context, v *Verified, requested string, now time.Time, pins ...Pin) (*ReleaseList, error) {
	var list *ReleaseList
	err := s.update(ctx, requested, v, func(h *history) error {
		if h.Release != nil {
			pins = h.Release.Signer.addPin(pins)
		}
		var changes []string
		var err error
		list, changes, err = checkReleaseList(v, requested, h.List, now, pins...)
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			return &TrustChangeError{Project: requested, Reasons: changes}
		}
		if list != nil {
			record := list.ListRecord()
			h.List = &record
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return list, nil
}

// AcceptRelease authenticates a release as [AuthenticateRelease] does, compares
// it with the last one and remembers it. Call it after checking the downloaded
// files and before using them.
//
// list is the result of [Store.AcceptReleaseList] that the release was selected
// with, which may be nil. AcceptRelease fails if another list was accepted
// since then. It also fails if there was no list, but the release shows that
// the project had one under another name.
func (s *Store) AcceptRelease(ctx context.Context, v *Verified, requested string, list *ReleaseList, pins ...Pin) (*Release, error) {
	var release *Release
	err := s.update(ctx, requested, v, func(h *history) error {
		switch {
		case list == nil && h.List != nil:
			return missingListError(requested)
		case list != nil && (h.List == nil || *h.List != list.ListRecord()):
			return fmt.Errorf("packslip: the release list of %s changed while the release was selected; try again", requested)
		}
		for _, signer := range h.signers() {
			pins = signer.addPin(pins)
		}
		var err error
		release, err = AuthenticateRelease(v, requested, pins...)
		if err != nil {
			return err
		}
		record := release.TrustRecord()
		if h.Release != nil {
			if changes := h.Release.Changes(record); len(changes) > 0 {
				return &TrustChangeError{Project: requested, Reasons: changes}
			}
		}
		h.Release = &record
		return nil
	})
	if err != nil {
		return nil, err
	}
	return release, nil
}

// Forget removes everything that is remembered of a project, under all of its
// names, and reports whether there was anything. The next release and list are
// then trusted like the first ones, even an older list or none.
func (s *Store) Forget(ctx context.Context, project string) (bool, error) {
	name, err := storeName(project)
	if err != nil {
		return false, fmt.Errorf("packslip: %w", err)
	}
	found := false
	err = s.edit(ctx, func(doc *storeDocument) error {
		before := len(doc.Projects)
		doc.Projects = slices.DeleteFunc(doc.Projects, func(h *history) bool { return slices.Contains(h.Names, name) })
		found = len(doc.Projects) < before
		return nil
	})
	return found && err == nil, err
}

// storeDocument is the content of the file.
type storeDocument struct {
	Version  int        `json:"version"`
	Projects []*history `json:"projects"`
}

// history is what is remembered of a project. At least one of Release and List
// is set.
type history struct {
	// Names are the names under which the project was requested, as given by
	// [storeName]. A repository that was renamed has several.
	Names   []string     `json:"names"`
	Release *TrustRecord `json:"release"`
	List    *ListRecord  `json:"list"`
}

func (h *history) signers() []SignerRecord {
	var signers []SignerRecord
	if h.Release != nil {
		signers = append(signers, h.Release.Signer)
	}
	if h.List != nil {
		signers = append(signers, h.List.Signer)
	}
	return signers
}

// repositoryID is empty if no certificate recorded one.
func (h *history) repositoryID() string {
	for _, signer := range h.signers() {
		if signer.RepositoryID != "" {
			return signer.RepositoryID
		}
	}
	return ""
}

// addPin holds a project to the repository that signed for it before.
func (r SignerRecord) addPin(pins []Pin) []Pin {
	if r.RepositoryID == "" {
		return pins
	}
	return append([]Pin{{Source: "the last accepted release or list", RepositoryID: r.RepositoryID}}, pins...)
}

// storeName is the form of a project's name by which it is remembered. GitHub
// ignores the case of the repository, but not of the subpath.
func storeName(project string) (string, error) {
	p, err := parseGitHubProject(project)
	if err != nil {
		return "", err
	}
	name := "github.com/" + lowerASCII(p.repository)
	if p.subpath != "" {
		name += "/" + p.subpath
	}
	return name, nil
}

func subpathOf(project string) string {
	p, _ := parseGitHubProject(project)
	return p.subpath
}

// update runs accept, which checks v and updates the history of the requested
// project, and stores the history if it succeeds.
func (s *Store) update(ctx context.Context, requested string, v *Verified, accept func(*history) error) error {
	name, err := storeName(requested)
	if err != nil {
		return fmt.Errorf("packslip: %w", err)
	}
	return s.edit(ctx, func(doc *storeDocument) error {
		i := slices.IndexFunc(doc.Projects, func(h *history) bool { return slices.Contains(h.Names, name) })
		known := i >= 0
		h := &history{Names: []string{name}}
		if known {
			h = doc.Projects[i]
		}
		if err := accept(h); err != nil {
			return err
		}
		// The repository may be known under another name. That is looked up only
		// now, after v was accepted for the requested name. Otherwise the ID
		// found here would pass a bundle of the known project off as a renamed
		// one, whatever name was requested.
		if v != nil && v.Certificate.SourceRepositoryIdentifier != "" {
			j := slices.IndexFunc(doc.Projects, func(other *history) bool {
				return other != h && other.repositoryID() == v.Certificate.SourceRepositoryIdentifier &&
					subpathOf(other.Names[0]) == subpathOf(name)
			})
			if j >= 0 {
				other := doc.Projects[j]
				if known {
					return fmt.Errorf("packslip: %s and %s turn out to be the same repository, but are remembered separately", requested, other.Names[0])
				}
				h, known = other, true
				if err := accept(h); err != nil {
					return err
				}
				h.Names = append(h.Names, name)
			}
		}
		if !known && len(h.signers()) > 0 {
			doc.Projects = append(doc.Projects, h)
		}
		return nil
	})
}

// edit changes the file under a lock. It leaves the file alone if change fails
// or changes nothing.
func (s *Store) edit(ctx context.Context, change func(*storeDocument) error) (err error) {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("packslip: create the trust store: %w", err)
	}
	lock, err := fslock.AcquireContext(ctx, s.path+".lock", storeLockTimeout)
	if err != nil {
		return fmt.Errorf("packslip: lock the trust store: %w", err)
	}
	defer func() { _ = lock.Release() }()

	doc := &storeDocument{Version: storeVersion, Projects: []*history{}}
	data, err := readFile(s.path)
	switch {
	case err == nil:
		// A damaged file must not look like a store that knows no project.
		if doc, err = parseStore(data); err != nil {
			return fmt.Errorf("packslip: invalid trust store %s: %w", s.path, err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("packslip: read the trust store: %w", err)
	}
	before, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := change(doc); err != nil {
		return err
	}
	after, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if bytes.Equal(before, after) {
		return nil
	}
	if after, err = json.MarshalIndent(doc, "", "  "); err != nil {
		return err
	}
	if err := atomicfile.WriteFilePreservingMode(s.path, append(after, '\n'), 0o600); err != nil {
		return fmt.Errorf("packslip: write the trust store: %w", err)
	}
	return nil
}

func readFile(path string) ([]byte, error) {
	f, err := atomicfile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// parseStore reads the file strictly. A missing or misspelled member could
// otherwise weaken a record without notice.
func parseStore(data []byte) (*storeDocument, error) {
	r := &reader{err: checkDocument(data)}
	o := r.object(data, "store")
	doc := &storeDocument{Projects: []*history{}}
	r.required(o, "version", &doc.Version)
	r.check(doc.Version == storeVersion, "version %d is not supported by this version of dbc", doc.Version)
	r.members(o, "version", "projects")

	names, repositories := map[string]bool{}, map[string]bool{}
	for _, p := range r.objects(o, "projects") {
		h := r.history(p)
		if r.err != nil {
			break
		}
		for _, name := range h.Names {
			r.check(!names[name], "%s: %s is listed twice", p.at("names"), name)
			names[name] = true
		}
		if id := h.repositoryID(); id != "" {
			repository := id + "/" + subpathOf(h.Names[0])
			r.check(!repositories[repository], "%s: repository ID %q is listed twice", p.path, id)
			repositories[repository] = true
		}
		doc.Projects = append(doc.Projects, h)
	}
	if r.err != nil {
		return nil, r.err
	}
	return doc, nil
}

// members requires o to have exactly the given members.
func (r *reader) members(o object, keys ...string) {
	for _, key := range keys {
		r.check(o.has(key), "%s is missing", o.at(key))
	}
	for key := range o.members {
		r.check(slices.Contains(keys, key), "%s is unknown", o.at(key))
	}
}

func (r *reader) history(o object) *history {
	r.members(o, "names", "release", "list")
	h := &history{Names: r.strings(o, "names")}
	r.check(len(h.Names) > 0, "%s is empty", o.at("names"))
	for _, name := range h.Names {
		want, err := storeName(name)
		r.check(err == nil && name == want, "%s: invalid name %q", o.at("names"), name)
		r.check(subpathOf(name) == subpathOf(h.Names[0]), "%s has different subpaths", o.at("names"))
	}
	if o.hasValue("release") {
		p := r.object(o.members["release"], o.at("release"))
		r.members(p, "signer", "attested_by", "provenance")
		h.Release = &TrustRecord{Signer: r.signer(p), AttestedBy: r.string(p, "attested_by"), Provenance: r.provenance(p)}
		by := h.Release.AttestedBy
		r.check(by == AttestedByVendor || by == AttestedByRepackager, "%s: unknown value %q", p.at("attested_by"), by)
	}
	if o.hasValue("list") {
		p := r.object(o.members["list"], o.at("list"))
		r.members(p, "signer", "sequence")
		h.List = &ListRecord{Signer: r.signer(p)}
		r.required(p, "sequence", &h.List.Sequence)
	}

	signers := h.signers()
	r.check(len(signers) > 0, "%s has neither a release nor a list", o.path)
	for _, signer := range signers {
		r.check(r.err != nil || subpathOf(signer.Project) == subpathOf(h.Names[0]), "%s: %s has another subpath", o.path, signer.Project)
		r.check(signer.RepositoryID == "" || signer.RepositoryID == h.repositoryID(), "%s has different repository IDs", o.path)
	}
	return h
}

func (r *reader) signer(o object) SignerRecord {
	p := r.object(o.members["signer"], o.at("signer"))
	r.members(p, "project", "repository_id", "identity", "pin_workflow")
	s := SignerRecord{Project: r.string(p, "project"), RepositoryID: r.string(p, "repository_id"), Identity: r.string(p, "identity")}
	r.required(p, "pin_workflow", &s.PinWorkflow)
	_, err := parseGitHubProject(s.Project)
	r.check(err == nil, "%s: invalid project %q", p.at("project"), s.Project)
	r.check(s.Identity != "", "%s is empty", p.at("identity"))
	return s
}

func (r *reader) provenance(o object) []BuildProvenance {
	builds := []BuildProvenance{}
	for _, p := range r.objects(o, "provenance") {
		r.members(p, "os", "arch", "libc", "variant", "links")
		b := BuildProvenance{OS: r.string(p, "os"), Arch: r.string(p, "arch"), LibC: r.string(p, "libc"), Variant: r.string(p, "variant")}
		for i, raw := range r.list(p, "links") {
			var n int
			r.decode(raw, item(p.at("links"), i), &n)
			r.check(n >= 0 && (i == 0 || n <= b.Links[i-1]), "%s is not in descending order", p.at("links"))
			b.Links = append(b.Links, n)
		}
		r.check(len(b.Links) > 0, "%s is empty", p.at("links"))
		r.check(!slices.ContainsFunc(builds, b.sameBuild), "%s is listed twice", p.path)
		builds = append(builds, b)
	}
	// Every release has an artifact, which is counted even without links.
	r.check(len(builds) > 0, "%s is empty", o.at("provenance"))
	return builds
}
