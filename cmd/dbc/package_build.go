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

package main

import (
	"fmt"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/driverpackage"
	"github.com/columnar-tech/dbc/internal/jsonschema"
)

type PackageCmd struct {
	Build *PackageBuildCmd `arg:"subcommand" help:"Build a driver package from a shared library"`
}

// PackageBuildCmd has pointers for optional values to tell an empty value,
// such as an unset variable in a CI script, from an option that is not given.
type PackageBuildCmd struct {
	Library string `arg:"positional,required" help:"Shared library of the driver"`
	ID      string `arg:"--id,required" placeholder:"ID" help:"Driver ID, the name to install the driver by"`
	// --version cannot be used: go-arg takes it for the global option.
	DriverVersion    string  `arg:"--driver-version,required" placeholder:"VERSION" help:"Version of the driver, such as 1.2.0 or v1.2.0"`
	Platform         *string `arg:"--platform" placeholder:"PLATFORM" help:"Platform of the library, such as linux_amd64 [default: this platform]"`
	ManifestTemplate *string `arg:"--manifest-template" placeholder:"FILE" help:"TOML template for the package's MANIFEST file; dbc fills in the version and file names"`
	Entrypoint       *string `arg:"--entrypoint" placeholder:"SYMBOL" help:"Name of the driver's init function; replaces the template's"`
	LicenseFile      *string `arg:"--license-file" placeholder:"FILE" help:"File to include as LICENSE"`
	NoticeFile       *string `arg:"--notice-file" placeholder:"FILE" help:"File to include as NOTICE"`
	SignatureFile    *string `arg:"--signature-file" placeholder:"FILE" help:"Detached OpenPGP signature of the library to include; dbc does not verify it"`
	OutputDir        *string `arg:"-o,--output-dir" placeholder:"DIR" help:"Directory to write to [default: current directory]"`
	Checksum         bool    `arg:"--checksum" help:"Also write the archive's SHA-256 hash to a .sha256 file"`
	Json             bool    `arg:"--json" help:"Print output as JSON instead of plaintext"`
}

func (PackageBuildCmd) Description() string {
	return "Build a driver package from a shared library.\n" +
		"The package is named ID_PLATFORM_vVERSION.tar.gz and replaces an existing file of that name."
}

func (c PackageBuildCmd) GetModel() tea.Model {
	return packageBuildModel{baseModel: defaultBaseModel(), cmd: c}
}

// options returns the build options, or an error if an option was given an
// empty value.
func (c PackageBuildCmd) options() (driverpackage.Options, error) {
	opts := driverpackage.Options{
		ID:          c.ID,
		Version:     c.DriverVersion,
		Platform:    config.PlatformTuple(),
		LibraryPath: c.Library,
		OutputDir:   ".",
		Checksum:    c.Checksum,
	}
	for _, o := range []struct {
		flag  string
		value *string
		dest  *string
	}{
		{"--platform", c.Platform, &opts.Platform},
		{"--manifest-template", c.ManifestTemplate, &opts.ManifestTemplatePath},
		{"--entrypoint", c.Entrypoint, &opts.Entrypoint},
		{"--license-file", c.LicenseFile, &opts.LicensePath},
		{"--notice-file", c.NoticeFile, &opts.NoticePath},
		{"--signature-file", c.SignatureFile, &opts.SignaturePath},
		{"--output-dir", c.OutputDir, &opts.OutputDir},
	} {
		if o.value == nil {
			continue
		}
		if *o.value == "" {
			return driverpackage.Options{}, fmt.Errorf("%s must not be empty", o.flag)
		}
		*o.dest = *o.value
	}
	return opts, nil
}

type packageBuildMsg driverpackage.Result

type packageBuildModel struct {
	baseModel

	cmd    PackageBuildCmd
	result driverpackage.Result
}

func (m packageBuildModel) Init() tea.Cmd {
	return func() tea.Msg {
		opts, err := m.cmd.options()
		if err != nil {
			return err
		}
		if m.cmd.Json {
			// JSON consumers get paths that do not depend on the directory
			// dbc ran in.
			if opts.OutputDir, err = filepath.Abs(opts.OutputDir); err != nil {
				return fmt.Errorf("invalid output directory: %w", err)
			}
		}
		result, err := driverpackage.Build(opts)
		if err != nil {
			return err
		}
		return packageBuildMsg(result)
	}
}

func (m packageBuildModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case packageBuildMsg:
		m.result = driverpackage.Result(msg)
		return m, tea.Quit
	default:
		bm, cmd := m.baseModel.Update(msg)
		m.baseModel = bm.(baseModel)
		return m, cmd
	}
}

func (m packageBuildModel) View() tea.View { return tea.NewView("") }

func (m packageBuildModel) IsJSONMode() bool { return m.cmd.Json }

func (m packageBuildModel) FinalOutput() string {
	if m.status != 0 {
		if m.cmd.Json {
			return marshalEnvelope("error", jsonschema.ErrorResponse{
				Code:    "package_build_failed",
				Message: m.err.Error(),
			})
		}
		return ""
	}
	r := m.result
	if m.cmd.Json {
		return marshalEnvelope("package.build.status", jsonschema.PackageBuildStatus{
			Status:        "built",
			Driver:        m.cmd.ID,
			Version:       r.Version,
			Platform:      r.Platform,
			ArchivePath:   r.ArchivePath,
			ArchiveSHA256: r.ArchiveSHA256,
			LibrarySHA256: r.LibrarySHA256,
			ChecksumPath:  r.ChecksumPath,
			SignatureFile: r.SignatureFile,
		})
	}
	out := "Built " + r.ArchivePath
	if r.ChecksumPath != "" {
		out += "\nWrote " + r.ChecksumPath
	}
	return out
}
