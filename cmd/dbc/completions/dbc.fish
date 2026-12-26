# fish completion for dbc            -*- shell-script -*-

# Tokens before the cursor with leading global options removed, so the
# subcommand is always at index 2.
function __fish_dbc_tokens
    set -l tokens (commandline -opc)
    printf '%s\n' $tokens[1]
    set -l i 2
    while test $i -le (count $tokens)
        switch $tokens[$i]
            case '-*'
                set i (math $i + 1)
            case '*'
                break
        end
    end
    if test $i -le (count $tokens)
        printf '%s\n' $tokens[$i..-1]
    end
end

# Helper function to check if a subcommand has been given
function __fish_dbc_needs_command
    set -l cmd (__fish_dbc_tokens)
    set -e cmd[1]
    if test (count $cmd) -eq 0
        return 0
    end
    return 1
end

# Helper function to check if we're using a specific subcommand
function __fish_dbc_using_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -gt 1
        if test $argv[1] = $cmd[2]
            return 0
        end
    end
    return 1
end

# Global options
complete -c dbc -n '__fish_dbc_needs_command' -l help -d 'Show help'
complete -c dbc -n '__fish_dbc_needs_command' -s h -d 'Show help'
complete -c dbc -n '__fish_dbc_needs_command' -l version -d 'Show version'
complete -c dbc -n '__fish_dbc_needs_command' -l quiet -s q -d 'Suppress all output'

# Subcommands
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'install' -d 'Install a driver'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'upgrade' -d 'Upgrade installed drivers'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'uninstall' -d 'Uninstall a driver'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'list' -d 'List all currently installed drivers'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'init' -d 'Create new driver list'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'add' -d 'Add one or more drivers to the driver list'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'sync' -d 'Install all drivers in the driver list'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'lock' -d 'Create or update the lock file from the driver list'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'search' -d 'Search for drivers'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'remove' -d 'Remove a driver from the driver list'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'info' -d 'Get detailed information about a specific driver'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'docs' -d 'Open driver documentation in a web browser'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'package' -d 'Build driver packages'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'registry' -d 'Show the configured driver registries'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'signing-key' -d 'Show the configured signing keys'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'completion' -d 'Generate shell completions'
complete -f -c dbc -n '__fish_dbc_needs_command' -a 'auth' -d 'Authenticate with a driver registry'

# install subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -s h -d 'Show Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l help -d 'Show Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l json-stream-progress -d 'Stream progress events as JSON lines (implies --json)'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l skip-package-signature-check -d 'Skip package signature verification'
complete -x -c dbc -n '__fish_dbc_using_subcommand install' -l signing-key -d 'Verify a local or URL archive with a named signing key from the user config'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l no-signing-key -d 'Treat a local or URL archive as unsigned'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l pre -d 'Allow implicit installation of pre-release versions'
complete -f -c dbc -n '__fish_dbc_using_subcommand install' -l level -s l -d 'Installation level' -xa 'user system'

# upgrade subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand upgrade' -l help -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand upgrade' -l all -d 'Consider all drivers at the install level'
complete -f -c dbc -n '__fish_dbc_using_subcommand upgrade' -l level -s l -d 'Installation level' -xa 'user system'
complete -f -c dbc -n '__fish_dbc_using_subcommand upgrade' -l yes -s y -d 'Apply the plan without confirmation'
complete -f -c dbc -n '__fish_dbc_using_subcommand upgrade' -l dry-run -d 'Show the plan without downloading or installing packages'
complete -f -c dbc -n '__fish_dbc_using_subcommand upgrade' -l json -d 'Print the plan and results as JSON'

# uninstall subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand uninstall' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_using_subcommand uninstall' -l level -s l -d 'Installation level' -xa 'user system'

# list subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand list' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand list' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand list' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_using_subcommand list' -l level -s l -d 'Config level to filter by' -xa 'user system'

# init subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand init' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand init' -l help -d 'Help'
complete -c dbc -n '__fish_dbc_using_subcommand init' -F -a '*.toml' -d 'File to create'

# add subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand add' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand add' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand add' -l pre -d 'Allow pre-release versions implicitly'
complete -c dbc -n '__fish_dbc_using_subcommand add' -l path -s p -r -F -a '*.toml' -d 'Driver list to add to'

# sync subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -l level -s l -d 'Installation level' -xa 'user system'
complete -c dbc -n '__fish_dbc_using_subcommand sync' -l path -s p -r -F -a '*.toml' -d 'Driver list to sync'
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -l skip-package-signature-check -d 'Skip package signature verification'
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -l locked -d 'Install what the lock file records without updating it'
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_using_subcommand sync' -l json-stream-progress -d 'Stream progress events as JSON lines (implies --json)'

# lock subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand lock' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand lock' -l help -d 'Help'
complete -c dbc -n '__fish_dbc_using_subcommand lock' -l path -s p -r -F -a '*.toml' -d 'Driver list to lock'
complete -f -c dbc -n '__fish_dbc_using_subcommand lock' -l json -d 'Print output as JSON instead of plaintext'

# search subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand search' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand search' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand search' -s v -d 'Verbose'
complete -f -c dbc -n '__fish_dbc_using_subcommand search' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_using_subcommand search' -l pre -d 'Include pre-release drivers and versions (hidden by default unless already installed)'

# remove subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand remove' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand remove' -l help -d 'Help'
complete -c dbc -n '__fish_dbc_using_subcommand remove' -l path -s p -r -F -a '*.toml' -d 'Driver list to remove from'

# info subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand info' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand info' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand info' -l json -d 'Print output as JSON instead of plaintext'

# docs subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand docs' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand docs' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand docs' -l no-open -d 'Print the documentation URL instead of opening it in a web browser'

# completion subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand completion' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand completion' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand completion' -a 'bash' -d 'Generate autocompletion script for bash'
complete -f -c dbc -n '__fish_dbc_using_subcommand completion' -a 'zsh' -d 'Generate autocompletion script for zsh'
complete -f -c dbc -n '__fish_dbc_using_subcommand completion' -a 'fish' -d 'Generate autocompletion script for fish'

# Helper function to check if we're using package subcommand and need a nested subcommand
function __fish_dbc_package_needs_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -eq 2
        if test $cmd[2] = "package"
            return 0
        end
    end
    return 1
end

# Helper function to check if we're using a specific package subcommand
function __fish_dbc_package_using_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -gt 2
        if test $cmd[2] = "package" -a $argv[1] = $cmd[3]
            return 0
        end
    end
    return 1
end

# package subcommand
complete -f -c dbc -n '__fish_dbc_package_needs_subcommand' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_package_needs_subcommand' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_package_needs_subcommand' -a 'build' -d 'Build a driver package from a shared library'

# package build subcommand
complete -c dbc -n '__fish_dbc_package_using_subcommand build' -s h -d 'Help'
complete -c dbc -n '__fish_dbc_package_using_subcommand build' -l help -d 'Help'
complete -x -c dbc -n '__fish_dbc_package_using_subcommand build' -l id -d 'Driver ID, the name to install the driver by'
complete -x -c dbc -n '__fish_dbc_package_using_subcommand build' -l driver-version -d 'Version of the driver'
complete -x -c dbc -n '__fish_dbc_package_using_subcommand build' -l platform -a 'linux_amd64 linux_arm64 macos_amd64 macos_arm64 windows_amd64 windows_arm64' -d 'Platform of the library'
complete -r -c dbc -n '__fish_dbc_package_using_subcommand build' -l manifest-template -d 'TOML template for the MANIFEST file of the package'
complete -x -c dbc -n '__fish_dbc_package_using_subcommand build' -l entrypoint -d 'Name of the init function of the driver'
complete -r -c dbc -n '__fish_dbc_package_using_subcommand build' -l license-file -d 'File to include as LICENSE'
complete -r -c dbc -n '__fish_dbc_package_using_subcommand build' -l notice-file -d 'File to include as NOTICE'
complete -r -c dbc -n '__fish_dbc_package_using_subcommand build' -l signature-file -d 'Detached OpenPGP signature of the library to include'
complete -x -c dbc -n '__fish_dbc_package_using_subcommand build' -l output-dir -s o -a '(__fish_complete_directories)' -d 'Directory to write to'
complete -c dbc -n '__fish_dbc_package_using_subcommand build' -l checksum -d 'Also write the SHA-256 hash of the archive to a .sha256 file'
complete -c dbc -n '__fish_dbc_package_using_subcommand build' -l json -d 'Print output as JSON instead of plaintext'

# Helper function to check if we're using registry subcommand and need a nested subcommand
function __fish_dbc_registry_needs_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -eq 2
        if test $cmd[2] = "registry"
            return 0
        end
    end
    return 1
end

# Helper function to check if we're using a specific registry subcommand
function __fish_dbc_registry_using_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -gt 2
        if test $cmd[2] = "registry" -a $argv[1] = $cmd[3]
            return 0
        end
    end
    return 1
end

# registry subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand registry' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand registry' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_registry_needs_subcommand' -a 'list' -d 'List the driver registries in use'

# registry list subcommand
complete -f -c dbc -n '__fish_dbc_registry_using_subcommand list' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_registry_using_subcommand list' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_registry_using_subcommand list' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_registry_using_subcommand list' -l no-project -d 'Skip dbc.toml and list the registries used by dbc install'

# Helper function to check if we're using signing-key subcommand and need a nested subcommand
function __fish_dbc_signing_key_needs_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -eq 2
        if test $cmd[2] = "signing-key"
            return 0
        end
    end
    return 1
end

# Helper function to check if we're using a specific signing-key subcommand
function __fish_dbc_signing_key_using_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -gt 2
        if test $cmd[2] = "signing-key" -a $argv[1] = $cmd[3]
            return 0
        end
    end
    return 1
end

# signing-key subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand signing-key' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand signing-key' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_signing_key_needs_subcommand' -a 'list' -d 'List the signing keys that can be referred to by name'

# signing-key list subcommand
complete -f -c dbc -n '__fish_dbc_signing_key_using_subcommand list' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_signing_key_using_subcommand list' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_signing_key_using_subcommand list' -l json -d 'Print output as JSON instead of plaintext'
complete -f -c dbc -n '__fish_dbc_signing_key_using_subcommand list' -l no-project -d 'Skip dbc.toml and list the keys accepted by dbc install --signing-key'

# Helper function to check if we're using auth subcommand and need a nested subcommand
function __fish_dbc_auth_needs_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -eq 2
        if test $cmd[2] = "auth"
            return 0
        end
    end
    return 1
end

# Helper function to check if we're using a specific auth subcommand
function __fish_dbc_auth_using_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -gt 2
        if test $cmd[2] = "auth" -a $argv[1] = $cmd[3]
            return 0
        end
    end
    return 1
end

# auth subcommand
complete -f -c dbc -n '__fish_dbc_using_subcommand auth' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_using_subcommand auth' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_needs_subcommand' -a 'login' -d 'Authenticate with a driver registry'
complete -f -c dbc -n '__fish_dbc_auth_needs_subcommand' -a 'logout' -d 'Log out from a driver registry'
complete -f -c dbc -n '__fish_dbc_auth_needs_subcommand' -a 'license' -d 'Manage license files'

# auth login subcommand
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand login' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand login' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand login' -l api-key -d 'Authenticate using an API key instead of OAuth'

# auth logout subcommand
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand logout' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand logout' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand logout' -l purge -d 'Remove all local auth credentials for dbc'

# Helper function to check if we need a license subcommand
function __fish_dbc_auth_license_needs_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -eq 3
        if test $cmd[2] = "auth" -a $cmd[3] = "license"
            return 0
        end
    end
    return 1
end

# Helper function to check if we're using a specific auth license subcommand
function __fish_dbc_auth_license_using_subcommand
    set -l cmd (__fish_dbc_tokens)
    if test (count $cmd) -gt 3
        if test $cmd[2] = "auth" -a $cmd[3] = "license" -a $argv[1] = $cmd[4]
            return 0
        end
    end
    return 1
end

# auth license subcommand
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand license' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_using_subcommand license' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_license_needs_subcommand' -a 'install' -d 'Install a license file'

# auth license install subcommand
complete -f -c dbc -n '__fish_dbc_auth_license_using_subcommand install' -s h -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_license_using_subcommand install' -l help -d 'Help'
complete -f -c dbc -n '__fish_dbc_auth_license_using_subcommand install' -l force -d 'Overwrite existing license and skip filename check'
complete -c dbc -n '__fish_dbc_auth_license_using_subcommand install' -F -a '*.lic' -d 'License file to install'
