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

package driverpackage

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// foundryTemplate has the shape of the ADBC Driver Foundry's templates.
const foundryTemplate = `# A comment
name = "ADBC Driver Foundry Driver for Example"
description = "An ADBC Driver for Example"
publisher = "ADBC Drivers Contributors"
license = "Apache-2.0"

[ADBC]
version = "v1.1.0"

[Driver]
entrypoint = "AdbcExampleInit"

[PostInstall]
messages = ["Install the client library."]
`

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func testOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		ID:          "example",
		Version:     "1.2.0",
		Platform:    "linux_amd64",
		LibraryPath: write(t, t.TempDir(), "libadbc_driver_example.so", "library"),
		OutputDir:   t.TempDir(),
	}
}

type entry struct {
	name, content string
}

func readArchive(t *testing.T, path string) []entry {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	require.NoError(t, err)
	assert.Empty(t, gz.Name)
	assert.True(t, gz.ModTime.IsZero())
	var entries []entry
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return entries
		}
		require.NoError(t, err)
		assert.EqualValues(t, tar.TypeReg, hdr.Typeflag)
		assert.EqualValues(t, 0o644, hdr.Mode)
		assert.Zero(t, hdr.Uid)
		assert.Zero(t, hdr.Gid)
		assert.Empty(t, hdr.Uname)
		assert.Empty(t, hdr.Gname)
		assert.True(t, hdr.ModTime.Equal(time.Unix(0, 0)))
		data, err := io.ReadAll(tr)
		require.NoError(t, err)
		entries = append(entries, entry{hdr.Name, string(data)})
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Name())
	}
	return out
}

func TestBuildMinimal(t *testing.T) {
	opts := testOptions(t)
	// The directory is created.
	opts.OutputDir = filepath.Join(opts.OutputDir, "a", "b")
	res, err := Build(opts)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(opts.OutputDir, "example_linux_amd64_v1.2.0.tar.gz"), res.ArchivePath)
	assert.Equal(t, []string{"example_linux_amd64_v1.2.0.tar.gz"}, names(t, opts.OutputDir))
	assert.Equal(t, []entry{
		{"MANIFEST", "name = 'example'\nversion = '1.2.0'\n\n[Files]\ndriver = 'libadbc_driver_example.so'\n"},
		{"libadbc_driver_example.so", "library"},
	}, readArchive(t, res.ArchivePath))
	archive, err := os.ReadFile(res.ArchivePath)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256(archive)), res.ArchiveSHA256)
	assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte("library"))), res.LibrarySHA256)
	assert.Empty(t, res.ChecksumPath)
	assert.Empty(t, res.SignatureFile)
}

func TestBuildWithEverything(t *testing.T) {
	opts := testOptions(t)
	in := t.TempDir()
	opts.Version = "v1.2.0-dev.3.gabc123+ci.7"
	opts.ManifestTemplatePath = write(t, in, "manifest.toml", foundryTemplate)
	opts.LicensePath = write(t, in, "license.txt", "the license")
	opts.NoticePath = write(t, in, "NOTICE.txt", "the notice")
	opts.SignaturePath = write(t, in, "any-name.asc", "the signature")
	opts.Checksum = true
	res, err := Build(opts)
	require.NoError(t, err)

	const name = "example_linux_amd64_v1.2.0-dev.3.gabc123+ci.7.tar.gz"
	assert.Equal(t, []string{name, name + ".sha256"}, names(t, opts.OutputDir))
	sum, err := os.ReadFile(res.ChecksumPath)
	require.NoError(t, err)
	assert.Equal(t, res.ArchiveSHA256+"  "+name+"\n", string(sum))
	assert.Equal(t, "libadbc_driver_example.so.sig", res.SignatureFile)

	entries := readArchive(t, res.ArchivePath)
	require.Len(t, entries, 5)
	assert.Equal(t, []entry{
		{"libadbc_driver_example.so", "library"},
		{"libadbc_driver_example.so.sig", "the signature"},
		{"LICENSE", "the license"},
		{"NOTICE", "the notice"},
	}, entries[1:])
	var manifest map[string]any
	require.NoError(t, toml.Unmarshal([]byte(entries[0].content), &manifest))
	assert.Equal(t, map[string]any{
		"name":        "ADBC Driver Foundry Driver for Example",
		"description": "An ADBC Driver for Example",
		"publisher":   "ADBC Drivers Contributors",
		"license":     "Apache-2.0",
		"version":     "1.2.0-dev.3.gabc123+ci.7",
		"ADBC":        map[string]any{"version": "v1.1.0"},
		"Driver":      map[string]any{"entrypoint": "AdbcExampleInit"},
		"PostInstall": map[string]any{"messages": []any{"Install the client library."}},
		"Files": map[string]any{
			"driver":    "libadbc_driver_example.so",
			"signature": "libadbc_driver_example.so.sig",
		},
	}, manifest)
}

// The archive depends on the contents of the files, not on where, when and
// how they are stored.
func TestBuildIsReproducible(t *testing.T) {
	build := func(mode os.FileMode, mtime time.Time) []byte {
		opts := testOptions(t)
		opts.ManifestTemplatePath = write(t, t.TempDir(), "manifest.toml", foundryTemplate)
		require.NoError(t, os.Chmod(opts.LibraryPath, mode))
		require.NoError(t, os.Chtimes(opts.LibraryPath, mtime, mtime))
		res, err := Build(opts)
		require.NoError(t, err)
		data, err := os.ReadFile(res.ArchivePath)
		require.NoError(t, err)
		return data
	}
	assert.Equal(t, build(0o644, time.Unix(1e9, 0)), build(0o755, time.Unix(15e8, 0)))
}

func TestBuildPlatforms(t *testing.T) {
	opts := testOptions(t)
	for in, want := range map[string]string{
		"linux_amd64":     "linux_amd64",
		"linux_x86_64":    "linux_amd64",
		"linux_arm64_gnu": "linux_arm64",
		"macos_amd64":     "macos_amd64",
		"darwin_aarch64":  "macos_arm64",
		"windows_amd64":   "windows_amd64",
		"windows_arm64":   "windows_arm64",
	} {
		opts.Platform = in
		res, err := Build(opts)
		require.NoError(t, err, in)
		assert.Equal(t, want, res.Platform)
		assert.Equal(t, "example_"+want+"_v1.2.0.tar.gz", filepath.Base(res.ArchivePath))
	}
	for _, in := range []string{
		"", "linux", "linux/amd64", "Linux_amd64", "linux_amd46", "win_amd64", "freebsd_amd64",
		"linux_amd64_musl", "linux_amd64_v3", "macos_arm64_gnu",
	} {
		opts.Platform = in
		_, err := Build(opts)
		assert.ErrorContains(t, err, "the supported platforms are linux_amd64,", in)
	}
}

func TestBuildRejectsOptions(t *testing.T) {
	empty := write(t, t.TempDir(), "empty", "")
	for name, tc := range map[string]struct {
		change func(*Options)
		want   string
	}{
		"empty ID":            {func(o *Options) { o.ID = "" }, "invalid driver ID"},
		"path as ID":          {func(o *Options) { o.ID = "../x" }, "invalid driver ID"},
		"reserved ID":         {func(o *Options) { o.ID = "con" }, "invalid driver ID"},
		"ID to escape in URL": {func(o *Options) { o.ID = "a#b" }, "use ASCII letters"},
		"hidden ID":           {func(o *Options) { o.ID = ".a" }, "use ASCII letters"},
		"empty version":       {func(o *Options) { o.Version = "" }, "invalid driver version"},
		"short version":       {func(o *Options) { o.Version = "1.2" }, "invalid driver version"},
		"double v":            {func(o *Options) { o.Version = "vv1.2.0" }, "invalid driver version"},
		"leading zero":        {func(o *Options) { o.Version = "1.02.0" }, "invalid driver version"},
		"missing library":     {func(o *Options) { o.LibraryPath += ".missing" }, "could not open the driver library"},
		"library directory":   {func(o *Options) { o.LibraryPath = filepath.Dir(o.LibraryPath) }, "driver library"},
		"empty library":       {func(o *Options) { o.LibraryPath = empty }, "is empty"},
		"empty signature":     {func(o *Options) { o.SignaturePath = empty }, "is empty"},
		"missing signature":   {func(o *Options) { o.SignaturePath = empty + ".sig" }, "could not open the signature file"},
		"missing license":     {func(o *Options) { o.LicensePath = empty + ".txt" }, "could not open the license file"},
		"empty license":       {func(o *Options) { o.LicensePath = empty }, "is empty"},
		"notice directory":    {func(o *Options) { o.NoticePath = filepath.Dir(empty) }, "notice file"},
		"missing notice":      {func(o *Options) { o.NoticePath = empty + ".txt" }, "could not open the notice file"},
		"missing template":    {func(o *Options) { o.ManifestTemplatePath = empty + ".toml" }, "could not open the manifest template"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := testOptions(t)
			tc.change(&opts)
			_, err := Build(opts)
			assert.ErrorContains(t, err, tc.want)
			assert.Empty(t, names(t, opts.OutputDir))
		})
	}
}

// What only the installer's checks find must not leave a file behind or touch
// an existing package.
func TestBuildKeepsExistingFilesOnFailure(t *testing.T) {
	for name, library := range map[string]string{
		"manifest name":     "Manifest",
		"attachment name":   "license",
		"receipt name":      "dbc-install-receipt.json",
		"unsafe name":       "nul.dll",
		"unreadable values": "",
	} {
		t.Run(name, func(t *testing.T) {
			if library == "nul.dll" && runtime.GOOS == "windows" {
				t.Skip("the file may be the NUL device")
			}
			opts := testOptions(t)
			opts.LicensePath = write(t, t.TempDir(), "LICENSE", "x")
			opts.Checksum = true
			_, err := Build(opts)
			require.NoError(t, err)
			before := readDir(t, opts.OutputDir)

			if library != "" {
				opts.LibraryPath = write(t, t.TempDir(), library, "other")
			} else {
				opts.ManifestTemplatePath = write(t, t.TempDir(), "m.toml", "publisher = 1")
			}
			_, err = Build(opts)
			require.ErrorContains(t, err, "the package would not be installable")
			assert.Equal(t, before, readDir(t, opts.OutputDir))
		})
	}
}

func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, name := range names(t, dir) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		files[name] = string(data)
	}
	return files
}

func TestBuildReplacesExistingFiles(t *testing.T) {
	opts := testOptions(t)
	opts.Checksum = true
	first, err := Build(opts)
	require.NoError(t, err)

	opts.LibraryPath = write(t, t.TempDir(), "libadbc_driver_example.so", "another library")
	before := readDir(t, opts.OutputDir)
	opts.Checksum = false
	_, err = Build(opts)
	require.ErrorContains(t, err, "pass --checksum to replace it, or remove it")
	assert.Equal(t, before, readDir(t, opts.OutputDir))

	opts.Checksum = true
	second, err := Build(opts)
	require.NoError(t, err)
	assert.NotEqual(t, first.ArchiveSHA256, second.ArchiveSHA256)
	sum, err := os.ReadFile(second.ChecksumPath)
	require.NoError(t, err)
	assert.Contains(t, string(sum), second.ArchiveSHA256)

	require.NoError(t, os.Remove(second.ChecksumPath))
	opts.Checksum = false
	third, err := Build(opts)
	require.NoError(t, err)
	assert.Equal(t, second.ArchiveSHA256, third.ArchiveSHA256)
	assert.Equal(t, []string{filepath.Base(third.ArchivePath)}, names(t, opts.OutputDir))
}

// A mistaken argument must not cost the user a file that dbc cannot rebuild.
func TestBuildDoesNotReplaceInputs(t *testing.T) {
	const archive = "example_linux_amd64_v1.2.0.tar.gz"
	for name, set := range map[string]func(*Options, string){
		"library":   func(o *Options, path string) { o.LibraryPath = path },
		"signature": func(o *Options, path string) { o.SignaturePath = path },
		"license":   func(o *Options, path string) { o.LicensePath = path },
		"template":  func(o *Options, path string) { o.ManifestTemplatePath = path },
	} {
		for _, output := range []string{archive, archive + ".sha256"} {
			t.Run(name+" "+output, func(t *testing.T) {
				opts := testOptions(t)
				opts.Checksum = true
				set(&opts, write(t, opts.OutputDir, output, "# the original"))
				_, err := Build(opts)
				require.ErrorContains(t, err, "would be replaced by the output file")
				assert.Equal(t, map[string]string{output: "# the original"}, readDir(t, opts.OutputDir))
			})
		}
	}
}

func TestBuildRejectsDirectoryAsOutput(t *testing.T) {
	const archive = "example_linux_amd64_v1.2.0.tar.gz"
	for _, output := range []string{archive, archive + ".sha256"} {
		t.Run(output, func(t *testing.T) {
			opts := testOptions(t)
			opts.Checksum = true
			require.NoError(t, os.Mkdir(filepath.Join(opts.OutputDir, output), 0o755))
			_, err := Build(opts)
			require.ErrorContains(t, err, "it is a directory")
			assert.Equal(t, []string{output}, names(t, opts.OutputDir))
		})
	}
}

// Links to an input count as the input. Another link is replaced, and the
// file it refers to is left alone.
func TestBuildWithLinksAsOutput(t *testing.T) {
	const archive = "example_linux_amd64_v1.2.0.tar.gz"
	for name, link := range map[string]func(string, string) error{"hard link": os.Link, "symbolic link": os.Symlink} {
		for _, file := range []string{archive, archive + ".sha256"} {
			t.Run(name+" "+file, func(t *testing.T) {
				opts := testOptions(t)
				opts.Checksum = true
				output := filepath.Join(opts.OutputDir, file)
				if err := link(opts.LibraryPath, output); err != nil {
					t.Skip(err)
				}
				_, err := Build(opts)
				require.ErrorContains(t, err, "would be replaced by the output file")

				require.NoError(t, os.Remove(output))
				other := write(t, t.TempDir(), "other", "other")
				require.NoError(t, link(other, output))
				_, err = Build(opts)
				require.NoError(t, err)
				assert.Equal(t, []string{archive, archive + ".sha256"}, names(t, opts.OutputDir))
				info, err := os.Lstat(output)
				require.NoError(t, err)
				assert.True(t, info.Mode().IsRegular())
				data, err := os.ReadFile(other)
				require.NoError(t, err)
				assert.Equal(t, "other", string(data))
			})
		}
	}
}

// pair is an archive and its checksum file.
func pair(archive, checksum string) map[string]string {
	return map[string]string{"a.tar.gz": archive, "a.tar.gz.sha256": checksum}
}

func TestReplacePair(t *testing.T) {
	for name, tc := range map[string]struct {
		existing, created, want map[string]string
		err                     string
	}{
		"new":      {nil, pair("new", "new sum"), pair("new", "new sum"), ""},
		"existing": {pair("old", "old sum"), pair("new", "new sum"), pair("new", "new sum"), ""},
		// A missing file cannot be moved, like one that is locked.
		"archive fails": {
			pair("old", "old sum"), map[string]string{"a.tar.gz.sha256": "new sum"},
			pair("old", "old sum"), "could not save the package",
		},
		"archive fails without a checksum file": {
			map[string]string{"a.tar.gz": "old"}, map[string]string{"a.tar.gz.sha256": "new sum"},
			map[string]string{"a.tar.gz": "old"}, "could not save the package",
		},
		"checksum fails": {
			pair("old", "old sum"), map[string]string{"a.tar.gz": "new"},
			map[string]string{"a.tar.gz": "new"}, "saved the package, but could not save its checksum file",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, temp := t.TempDir(), t.TempDir()
			for file, content := range tc.existing {
				write(t, dir, file, content)
			}
			for file, content := range tc.created {
				write(t, temp, file, content)
			}
			previous := filepath.Join(temp, "previous")
			err := replacePair(filepath.Join(temp, "a.tar.gz"), filepath.Join(dir, "a.tar.gz"), previous)
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.err)
			}
			assert.Equal(t, tc.want, readDir(t, dir))
			assert.NoFileExists(t, previous)
		})
	}
}

// Another process can create a directory after Build checked the outputs. Its
// contents must survive.
func TestReplacePairKeepsUnexpectedDirectory(t *testing.T) {
	dir, temp := t.TempDir(), t.TempDir()
	for file, content := range pair("new", "new sum") {
		write(t, temp, file, content)
	}
	unexpected := filepath.Join(dir, "a.tar.gz.sha256")
	require.NoError(t, os.Mkdir(unexpected, 0o755))
	write(t, unexpected, "file", "kept")
	previous := filepath.Join(temp, "previous")
	err := replacePair(filepath.Join(temp, "a.tar.gz"), filepath.Join(dir, "a.tar.gz"), previous)
	require.ErrorContains(t, err, "could not remove the old checksum file")
	assert.Equal(t, map[string]string{"file": "kept"}, readDir(t, previous))
}
