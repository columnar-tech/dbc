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
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkipPackageSignatureCheckFlag(t *testing.T) {
	for _, tc := range []struct {
		name string
		argv []string
		// skip reads the effective setting of the parsed command's model.
		skip func(*cmds) bool
		// deprecated is whether the deprecated --no-verify was given.
		deprecated func(*cmds) bool
	}{
		{
			name: "install",
			argv: []string{"install", "--skip-package-signature-check", "drv.tar.gz"},
			skip: func(a *cmds) bool {
				return a.Install.GetModelCustom(testBaseModel()).(progressiveInstallModel).check.kind == checkSkipped
			},
			deprecated: func(a *cmds) bool { return a.Install.NoVerify },
		},
		{
			name: "install_deprecated",
			argv: []string{"install", "--no-verify", "drv.tar.gz"},
			skip: func(a *cmds) bool {
				return a.Install.GetModelCustom(testBaseModel()).(progressiveInstallModel).check.kind == checkSkipped
			},
			deprecated: func(a *cmds) bool { return a.Install.NoVerify },
		},
		{
			name:       "sync",
			argv:       []string{"sync", "--skip-package-signature-check"},
			skip:       func(a *cmds) bool { return a.Sync.newModel(testBaseModel()).skipSignature },
			deprecated: func(a *cmds) bool { return a.Sync.NoVerify },
		},
		{
			name:       "sync_deprecated",
			argv:       []string{"sync", "--no-verify"},
			skip:       func(a *cmds) bool { return a.Sync.newModel(testBaseModel()).skipSignature },
			deprecated: func(a *cmds) bool { return a.Sync.NoVerify },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := &cmds{}
			p, err := newParser(args)
			require.NoError(t, err)
			require.NoError(t, p.Parse(tc.argv))
			assert.True(t, tc.skip(args), "both names skip the signature check")

			var stderr bytes.Buffer
			warnNoVerifyDeprecated(&stderr, tc.deprecated(args))
			if tc.deprecated(args) {
				assert.Equal(t, "warning: --no-verify is deprecated; use --skip-package-signature-check instead\n", stderr.String())
			} else {
				assert.Empty(t, stderr.String())
			}
		})
	}
}

func TestNoVerifyHiddenFromHelp(t *testing.T) {
	for _, sub := range []string{"install", "sync"} {
		t.Run(sub, func(t *testing.T) {
			args := &cmds{}
			p, err := newParser(args)
			require.NoError(t, err)
			_ = p.Parse([]string{sub, "--help"})
			var help bytes.Buffer
			p.WriteHelpForSubcommand(&help, sub)
			assert.Contains(t, help.String(), "--skip-package-signature-check")
			assert.NotContains(t, help.String(), "--no-verify")
		})
	}
}
