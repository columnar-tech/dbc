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
use std::path::PathBuf;

/// Client configuration. By default, loads the user's global `config.toml`
/// and uses credentials stored by [`login`](crate::login) or `dbc auth login`.
///
/// Build with [`ClientConfig::default()`] and the option methods. A nonempty
/// [`base_url`](Self::base_url) or explicit [`registries`](Self::registries)
/// list (including an empty list) replaces all file-based registry configuration;
/// setting both is an error. Without either, project registries take priority
/// over global registries, then dbc's built-in registries. Configuration load
/// errors are returned by [`Client::with_config`](crate::Client::with_config).
#[derive(Debug, Clone, Default)]
#[non_exhaustive]
pub struct ClientConfig {
    /// A single explicit registry URL; an empty string is treated as omitted.
    /// A nonempty value is mutually exclusive with `registries`.
    pub base_url: Option<String>,
    /// Explicit registries, used verbatim. `Some(vec![])` disables all
    /// registries; `None` uses configuration files and built-in registries.
    pub registries: Option<Vec<Registry>>,
    /// Whether to load the user's global registry configuration.
    pub registry_config: RegistryConfig,
    /// Project `dbc.toml` to load. No project file is discovered automatically.
    pub project_file: Option<PathBuf>,
    /// Whether hosts without an injected credential use stored credentials.
    pub credential_store: CredentialStore,
    /// Token credential replacing stored credentials for its registry's
    /// host. Other hosts still use the store unless it is disabled.
    pub credential: Option<Credential>,
}

impl ClientConfig {
    /// Use a single nonempty registry URL, ignoring global and project
    /// configuration. An empty string is treated as omitted.
    pub fn base_url(mut self, url: impl Into<String>) -> Self {
        self.base_url = Some(url.into());
        self
    }

    /// Use an explicit registry list instead of global and project
    /// configuration. An empty list disables all registries.
    /// Must not be combined with a nonempty `base_url`.
    pub fn registries(mut self, registries: Vec<Registry>) -> Self {
        self.registries = Some(registries);
        self
    }

    /// Choose whether to load the user's global `config.toml`.
    pub fn registry_config(mut self, registry_config: RegistryConfig) -> Self {
        self.registry_config = registry_config;
        self
    }

    /// Load `registries` and `exclude_builtin_registries` from a project `dbc.toml`.
    /// A missing or invalid file is an error unless explicit registries
    /// (or a nonempty `base_url`) override it.
    pub fn project_file(mut self, path: impl Into<PathBuf>) -> Self {
        self.project_file = Some(path.into());
        self
    }

    /// Choose whether to look up stored credentials for other hosts.
    pub fn credential_store(mut self, credential_store: CredentialStore) -> Self {
        self.credential_store = credential_store;
        self
    }

    /// Inject a token credential for its registry's host.
    pub fn credential(mut self, credential: Credential) -> Self {
        self.credential = Some(credential);
        self
    }
}

/// One registry in an explicit [`ClientConfig::registries`] list.
#[derive(Debug, Clone, PartialEq, Eq)]
#[non_exhaustive]
pub struct Registry {
    pub url: String,
    pub name: Option<String>,
    /// How the registry's driver packages are verified. `None` uses the
    /// built-in Columnar key.
    pub signing_key: Option<SigningKey>,
}

impl Registry {
    pub fn new(url: impl Into<String>) -> Self {
        Self { url: url.into(), name: None, signing_key: None }
    }

    pub fn name(mut self, name: impl Into<String>) -> Self {
        self.name = Some(name.into());
        self
    }

    pub fn signing_key(mut self, signing_key: SigningKey) -> Self {
        self.signing_key = Some(signing_key);
        self
    }
}

/// How the driver packages of an explicit [`Registry`] are verified.
#[derive(Debug, Clone, PartialEq, Eq)]
#[non_exhaustive]
pub enum SigningKey {
    /// Verify with this ASCII-armored OpenPGP public key.
    PublicKey(String),
    /// The registry's packages are not signed and are not verified. The
    /// archive hash that the registry publishes is still checked.
    Unsigned,
}

/// Whether to load the user's global registry configuration.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum RegistryConfig {
    /// Load `config.toml` from the same directory as the dbc CLI. A missing
    /// file uses built-in defaults; an unreadable or invalid file is an error.
    #[default]
    Default,
    /// Skip the global file. An explicitly selected project file still applies.
    None,
}

/// Whether a client uses dbc's stored credentials to authenticate.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum CredentialStore {
    /// Use stored credentials for hosts without an injected credential.
    /// Cached lookups may miss external store changes until the process restarts.
    #[default]
    Default,
    /// Stored credentials are never used to authenticate. An injected
    /// credential still works; its refreshed token is never written to dbc's
    /// credential file, but using it with Columnar's registry can still write
    /// dbc's license file.
    None,
}

#[derive(Debug, Clone, Default)]
pub struct Credential {
    pub registry_url: String,
    pub auth_uri: String,
    pub token: Option<String>,
    pub refresh_token: Option<String>,
    pub client_id: Option<String>,
}

/// Where drivers are installed, uninstalled, and listed.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub enum InstallLocation {
    /// The location `dbc install` uses without `-l`: the first of
    /// `ADBC_DRIVER_PATH`, `$VIRTUAL_ENV`, or `$CONDA_PREFIX` that is set,
    /// otherwise the user level. The variables are read at each call.
    #[default]
    Default,
    /// dbc's user-level location, as `dbc install -l user`.
    User,
    /// dbc's system-level location, as `dbc install -l system`; usually needs
    /// elevated privileges.
    System,
    /// An explicit driver directory.
    Directory(PathBuf),
}

/// Options for [`Client::install_with`](crate::Client::install_with). The
/// default verifies the driver's signature.
#[derive(Debug, Clone, Default)]
#[non_exhaustive]
pub struct InstallOptions {
    pub(crate) skip_package_signature_check: bool,
}

impl InstallOptions {
    /// Skip signature verification, like the CLI's
    /// `--skip-package-signature-check`. Only for drivers from a trusted
    /// private registry.
    pub fn skip_package_signature_check(mut self, skip: bool) -> Self {
        self.skip_package_signature_check = skip;
        self
    }
}

#[derive(Debug, Clone)]
#[non_exhaustive]
pub struct Driver {
    pub path: String,
    pub title: String,
    pub license: String,
    pub description: String,
    pub docs_url: Option<String>,
    /// Base URL of the registry the driver came from; distinguishes drivers
    /// with the same path on several registries.
    pub registry: String,
}

#[derive(Debug, Clone)]
#[non_exhaustive]
pub struct SearchResult {
    pub drivers: Vec<Driver>,
    /// Set when some registries failed but others answered (partial result).
    pub warning: Option<String>,
}

#[derive(Debug, Clone)]
#[non_exhaustive]
pub struct Latest {
    pub version: String,
    pub url: String,
}

#[derive(Debug, Clone)]
#[non_exhaustive]
pub struct ResolveResult {
    pub path: String,
    pub platform: String,
    pub versions: Vec<String>,
    /// Newest stable package for `platform`, if any.
    pub latest: Option<Latest>,
    /// Set when the index of a registry that shares the driver's signer could
    /// not be fetched, so the result covers only the other registries.
    pub warning: Option<String>,
}

#[derive(Debug, Clone)]
#[non_exhaustive]
pub struct Manifest {
    pub id: String,
    pub name: String,
    pub version: String,
    pub source: String,
    pub driver_path: String,
}

#[derive(Debug, Clone)]
#[non_exhaustive]
pub struct InstalledDriver {
    pub id: String,
    pub name: String,
    pub version: String,
    /// Where the driver's manifest was installed: a directory, or a registry
    /// key for user/system installs on Windows.
    pub file_path: String,
}
