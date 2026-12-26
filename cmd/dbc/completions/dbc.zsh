#compdef dbc
compdef _dbc dbc

# zsh completion for dbc                -*- shell-script -*-

function _dbc {
    local line state

    # Global options are declared as _arguments specs (not listed as values
    # below) so _arguments offers them and skips them when locating the
    # subcommand.
    _arguments -C \
        '(-h --help)'{-h,--help}'[Show help]' \
        '--version[Show version]' \
        '(-q --quiet)'{-q,--quiet}'[Suppress all output]' \
        "1: :->subcommand" \
        "*::arg:->args"

    case $state in
        subcommand)
            _values "dbc command" \
                'install[Install a driver]' \
                'upgrade[Upgrade installed drivers]' \
                'uninstall[Uninstall a driver]' \
                'list[List all currently installed drivers]' \
                'init[Create new driver list]' \
                'add[Add one or more drivers to the driver list]' \
                'sync[Install all drivers in the driver list]' \
                'lock[Create or update the lock file from the driver list]' \
                'search[Search for drivers]' \
                'info[Get detailed information about a specific driver]' \
                'docs[Open driver documentation in a web browser]' \
                'remove[Remove a driver from the driver list]' \
                'package[Build driver packages]' \
                'registry[Show the configured driver registries]' \
                'signing-key[Show the configured signing keys]' \
                'completion[Generate shell completions]' \
                'auth[Authenticate with a driver registry]'
        ;;
        args)
            case $line[1] in
                install)
                    _dbc_install_completions
                ;;
                upgrade)
                    _dbc_upgrade_completions
                ;;
                uninstall)
                    _dbc_uninstall_completions
                ;;
                list)
                    _dbc_list_completions
                ;;
                init)
                    _dbc_init_completions
                ;;
                add)
                    _dbc_add_completions
                ;;
                sync)
                    _dbc_sync_completions
                ;;
                lock)
                    _dbc_lock_completions
                ;;
                search)
                    _dbc_search_completions
                ;;
                info)
                    _dbc_info_completions
                ;;
                docs)
                    _dbc_docs_completions
                ;;
                remove)
                    _dbc_remove_completions
                ;;
                package)
                    _dbc_package_completions
                ;;
                registry)
                    _dbc_registry_completions
                ;;
                signing-key)
                    _dbc_signing_key_completions
                ;;
                completion)
                    _dbc_completion_completions
                ;;
                auth)
                    _dbc_auth_completions
                ;;
            esac
        ;;
    esac
}

function _dbc_install_completions {
    _arguments \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '(--signing-key --no-signing-key)--skip-package-signature-check[skip package signature verification]' \
        '(--no-signing-key --skip-package-signature-check)--signing-key[verify a local or URL archive with a named signing key from the user config]:key name: ' \
        '(--signing-key --skip-package-signature-check)--no-signing-key[treat a local or URL archive as unsigned]' \
        '--json[Print output as JSON instead of plaintext]' \
        '--json-stream-progress[Stream progress events as JSON lines (implies --json)]' \
        '--pre[Allow implicit installation of pre-release versions]' \
        '(-l)--level[installation level]: :(user system)' \
        '(--level)-l[installation level]: :(user system)' \
        ':driver name: '
}

function _dbc_upgrade_completions {
    _arguments \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '(*)--all[Consider all drivers at the install level]' \
        '(-l)--level[installation level]: :(user system)' \
        '(--level)-l[installation level]: :(user system)' \
        '(-y --yes)'{-y,--yes}'[Apply the plan without confirmation]' \
        '--dry-run[Show the plan without downloading or installing packages]' \
        '--json[Print the plan and results as JSON]' \
        '(--all)*:driver name: '
}

function _dbc_uninstall_completions {
    _arguments \
        '(-l)--level[installation level]: :(user system)' \
        '(--level)-l[installation level]: :(user system)' \
        '--json[Print output as JSON instead of plaintext]' \
        ':driver name: '
}

function _dbc_list_completions {
    _arguments \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '(-l)--level[config level]: :(user system)' \
        '(--level)-l[config level]: :(user system)' \
        '--json[Print output as JSON instead of plaintext]'
}

function _dbc_init_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--json[Print output as JSON instead of plaintext]' \
        ':file to create:_files -g \*.toml'
}

function _dbc_add_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--pre[Allow pre-release versions implicitly]' \
        '--json[Print output as JSON instead of plaintext]' \
        '(-p)--path[driver list to add to]: :_files -g \*.toml' \
        '(--path)-p[driver list to add to]: :_files -g \*.toml' \
        ':driver name: '
}

function _dbc_sync_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '(-l)--level[installation level]: :(user system)' \
        '(--level)-l[installation level]: :(user system)' \
        '(-p)--path[driver list to add to]: :_files -g \*.toml' \
        '(--path)-p[driver list to add to]: :_files -g \*.toml' \
        '--skip-package-signature-check[skip package signature verification]' \
        '--locked[install what the lock file records without updating it]' \
        '--json[Print output as JSON instead of plaintext]' \
        '--json-stream-progress[Stream progress events as JSON lines (implies --json)]'
}

function _dbc_lock_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '(-p)--path[driver list to lock]: :_files -g \*.toml' \
        '(--path)-p[driver list to lock]: :_files -g \*.toml' \
        '--json[Print output as JSON instead of plaintext]'
}

function _dbc_search_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '-v[verbose]' \
        '--json[Print output as JSON instead of plaintext]' \
        '--pre[Include pre-release drivers and versions (hidden by default unless already installed)]' \
        ':search term: '
}

function _dbc_info_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--json[Print output as JSON instead of plaintext]' \
        ':driver name: '
}

function _dbc_docs_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--no-open[Print the documentation URL instead of opening it in a web browser]' \
        ':driver name: '
}

function _dbc_remove_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--json[Print output as JSON instead of plaintext]' \
        '(-p)--path[driver list to remove from]: :_files -g \*.toml' \
        '(--path)-p[driver list to remove from]: :_files -g \*.toml' \
        ':driver name: '
}

function _dbc_completion_completions {
    _arguments  \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        ':shell type:(bash zsh fish)'
}

function _dbc_package_completions {
    local line state

    _arguments -C \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        "1: :->package_subcommand" \
        "*::arg:->package_args"

    case $state in
        package_subcommand)
            _values "package subcommand" \
                'build[Build a driver package from a shared library]'
        ;;
        package_args)
            case $line[1] in
                build)
                    _arguments \
                        '(--help)-h[Help]' \
                        '(-h)--help[Help]' \
                        '--id[Driver ID, the name to install the driver by]: :' \
                        '--driver-version[Version of the driver]: :' \
                        '--platform[Platform of the library]: :(linux_amd64 linux_arm64 macos_amd64 macos_arm64 windows_amd64 windows_arm64)' \
                        '--manifest-template[TOML template for the MANIFEST file of the package]: :_files' \
                        '--entrypoint[Name of the init function of the driver]: :' \
                        '--license-file[File to include as LICENSE]: :_files' \
                        '--notice-file[File to include as NOTICE]: :_files' \
                        '--signature-file[Detached OpenPGP signature of the library to include]: :_files' \
                        '(-o)--output-dir[Directory to write to]: :_files -/' \
                        '(--output-dir)-o[Directory to write to]: :_files -/' \
                        '--checksum[Also write the SHA-256 hash of the archive to a .sha256 file]' \
                        '--json[Print output as JSON instead of plaintext]' \
                        ':driver library:_files'
                ;;
            esac
        ;;
    esac
}

function _dbc_registry_completions {
    local line state

    _arguments -C \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        "1: :->registry_subcommand" \
        "*::arg:->registry_args"

    case $state in
        registry_subcommand)
            _values "registry subcommand" \
                'list[List the driver registries in use]'
        ;;
        registry_args)
            case $line[1] in
                list)
                    _arguments \
                        '(--help)-h[Help]' \
                        '(-h)--help[Help]' \
                        '--json[Print output as JSON instead of plaintext]' \
                        '--no-project[Skip dbc.toml and list the registries used by dbc install]'
                ;;
            esac
        ;;
    esac
}

function _dbc_signing_key_completions {
    local line state

    _arguments -C \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        "1: :->signing_key_subcommand" \
        "*::arg:->signing_key_args"

    case $state in
        signing_key_subcommand)
            _values "signing-key subcommand" \
                'list[List the signing keys that can be referred to by name]'
        ;;
        signing_key_args)
            case $line[1] in
                list)
                    _arguments \
                        '(--help)-h[Help]' \
                        '(-h)--help[Help]' \
                        '--json[Print output as JSON instead of plaintext]' \
                        '--no-project[Skip dbc.toml and list the keys accepted by dbc install --signing-key]'
                ;;
            esac
        ;;
    esac
}

function _dbc_auth_completions {
    local line state

    _arguments -C \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        "1: :->auth_subcommand" \
        "*::arg:->auth_args"

    case $state in
        auth_subcommand)
            _values "auth subcommand" \
                'login[Authenticate with a driver registry]' \
                'logout[Log out from a driver registry]' \
                'license[Manage license files]'
        ;;
        auth_args)
            case $line[1] in
                login)
                    _dbc_auth_login_completions
                ;;
                logout)
                    _dbc_auth_logout_completions
                ;;
                license)
                    _dbc_auth_license_completions
                ;;
            esac
        ;;
    esac
}

function _dbc_auth_login_completions {
    _arguments \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--api-key[Authenticate using an API key instead of OAuth]: :' \
        ':registry URL: '
}

function _dbc_auth_logout_completions {
    _arguments \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--purge[Remove all local auth credentials for dbc]' \
        ':registry URL: '
}

function _dbc_auth_license_completions {
    local line state

    _arguments -C \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        "1: :->license_subcommand" \
        "*::arg:->license_args"

    case $state in
        license_subcommand)
            _values "license subcommand" \
                'install[Install a license file]'
        ;;
        license_args)
            case $line[1] in
                install)
                    _dbc_auth_license_install_completions
                ;;
            esac
        ;;
    esac
}

function _dbc_auth_license_install_completions {
    _arguments \
        '(--help)-h[Help]' \
        '(-h)--help[Help]' \
        '--force[Overwrite existing license and skip filename check]' \
        ':license file:_files -g \*.lic'
}

# don't run the completion function when being source-d or eval-d
if [ "$funcstack[1]" = "_dbc" ]; then
    _dbc
fi
