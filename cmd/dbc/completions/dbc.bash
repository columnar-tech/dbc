# bash completion for dbc                 -*- shell-script -*-

_dbc() {
    local cur prev words cword
    _init_completion || return

    local subcommands="install upgrade uninstall list init add sync lock search info docs remove package registry signing-key completion auth"
    local global_opts="--help -h --version --quiet -q"

    # Skip leading global options to find the subcommand.
    local i=1
    while [[ $i -lt $COMP_CWORD ]]; do
        case "${COMP_WORDS[i]}" in
            -*)
                ((i += 1))
                ;;
            *)
                break
                ;;
        esac
    done

    # If we're completing the subcommand itself
    if [[ $i -ge $COMP_CWORD ]]; then
        COMPREPLY=($(compgen -W "$subcommands $global_opts" -- "$cur"))
        return 0
    fi

    local subcommand="${COMP_WORDS[i]}"

    # The per-subcommand completers index COMP_WORDS positionally (subcommand
    # at 1), so hand them a view with the global options removed.
    local -a sub_words=("${COMP_WORDS[0]}" "${COMP_WORDS[@]:i}")
    local sub_cword=$((COMP_CWORD - i + 1))
    local -a COMP_WORDS=("${sub_words[@]}")
    local COMP_CWORD=$sub_cword

    case "$subcommand" in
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
        *)
            COMPREPLY=()
            ;;
    esac
}

_dbc_install_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --level|-l)
            COMPREPLY=($(compgen -W "user system" -- "$cur"))
            return 0
            ;;
        --signing-key)
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "--json --json-stream-progress --skip-package-signature-check --signing-key --no-signing-key --level -l --pre" -- "$cur"))
        return 0
    fi

    # Driver name completion (no specific completion available)
    COMPREPLY=()
}

_dbc_upgrade_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --level|-l)
            COMPREPLY=($(compgen -W "user system" -- "$cur"))
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --help --all --level -l --yes -y --dry-run --json" -- "$cur"))
        return 0
    fi

    COMPREPLY=()
}

_dbc_uninstall_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --level|-l)
            COMPREPLY=($(compgen -W "user system" -- "$cur"))
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "--json --level -l" -- "$cur"))
        return 0
    fi

    # Driver name completion (no specific completion available)
    COMPREPLY=()
}

_dbc_list_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --level|-l)
            COMPREPLY=($(compgen -W "user system" -- "$cur"))
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "--json --level -l" -- "$cur"))
        return 0
    fi

    COMPREPLY=()
}

_dbc_init_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --json" -- "$cur"))
        return 0
    fi

    # Complete .toml files
    COMPREPLY=($(compgen -f -X '!*.toml' -- "$cur"))
    # Add directory completion as well
    if [[ -d "$cur" ]]; then
        COMPREPLY+=($(compgen -d -- "$cur"))
    fi
}

_dbc_add_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --path|-p)
            # Complete .toml files
            COMPREPLY=($(compgen -f -X '!*.toml' -- "$cur"))
            if [[ -d "$cur" ]]; then
                COMPREPLY+=($(compgen -d -- "$cur"))
            fi
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --path -p --pre --json" -- "$cur"))
        return 0
    fi

    # Driver name completion (no specific completion available)
    COMPREPLY=()
}

_dbc_sync_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --level|-l)
            COMPREPLY=($(compgen -W "user system" -- "$cur"))
            return 0
            ;;
        --path|-p)
            # Complete .toml files
            COMPREPLY=($(compgen -f -X '!*.toml' -- "$cur"))
            if [[ -d "$cur" ]]; then
                COMPREPLY+=($(compgen -d -- "$cur"))
            fi
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --level -l --path -p --skip-package-signature-check --locked --json --json-stream-progress" -- "$cur"))
        return 0
    fi

    COMPREPLY=()
}

_dbc_lock_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --path|-p)
            # Complete .toml files
            COMPREPLY=($(compgen -f -X '!*.toml' -- "$cur"))
            if [[ -d "$cur" ]]; then
                COMPREPLY+=($(compgen -d -- "$cur"))
            fi
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --path -p --json" -- "$cur"))
        return 0
    fi

    COMPREPLY=()
}

_dbc_search_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h -v --json --pre" -- "$cur"))
        return 0
    fi

    # Search term completion (no specific completion available)
    COMPREPLY=()
}

_dbc_info_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "--json" -- "$cur"))
        return 0
    fi

    # Driver name completion (no specific completion available)
    COMPREPLY=()
}

_dbc_docs_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "--no-open" -- "$cur"))
        return 0
    fi

    # Driver name completion (no specific completion available)
    COMPREPLY=()
}

_dbc_remove_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --path|-p)
            # Complete .toml files
            COMPREPLY=($(compgen -f -X '!*.toml' -- "$cur"))
            if [[ -d "$cur" ]]; then
                COMPREPLY+=($(compgen -d -- "$cur"))
            fi
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --path -p --json" -- "$cur"))
        return 0
    fi

    # Driver name completion (no specific completion available)
    COMPREPLY=()
}

_dbc_completion_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    # If we're at position 2 (right after "completion"), suggest shell types
    if [[ $COMP_CWORD -eq 2 ]]; then
        if [[ "$cur" == -* ]]; then
            COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        else
            COMPREPLY=($(compgen -W "bash zsh fish" -- "$cur"))
        fi
        return 0
    fi

    # If we've already specified a shell, just offer help
    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        return 0
    fi

    COMPREPLY=()
}

_dbc_package_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    # If we're at position 2 (right after "package"), suggest subcommands
    if [[ $COMP_CWORD -eq 2 ]]; then
        if [[ "$cur" == -* ]]; then
            COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        else
            COMPREPLY=($(compgen -W "build" -- "$cur"))
        fi
        return 0
    fi

    case "${COMP_WORDS[2]}" in
        build)
            case "$prev" in
                --id|--driver-version|--entrypoint)
                    COMPREPLY=()
                    return 0
                    ;;
                --platform)
                    COMPREPLY=($(compgen -W "linux_amd64 linux_arm64 macos_amd64 macos_arm64 windows_amd64 windows_arm64" -- "$cur"))
                    return 0
                    ;;
                --output-dir|-o)
                    COMPREPLY=($(compgen -d -- "$cur"))
                    return 0
                    ;;
            esac
            if [[ "$cur" == -* ]]; then
                COMPREPLY=($(compgen -W "-h --help --id --driver-version --platform --manifest-template --entrypoint --license-file --notice-file --signature-file --output-dir -o --checksum --json" -- "$cur"))
                return 0
            fi
            COMPREPLY=($(compgen -f -- "$cur"))
            ;;
        *)
            COMPREPLY=()
            ;;
    esac
}

_dbc_registry_completions() {
    local cur
    cur="${COMP_WORDS[COMP_CWORD]}"

    # If we're at position 2 (right after "registry"), suggest subcommands
    if [[ $COMP_CWORD -eq 2 ]]; then
        if [[ "$cur" == -* ]]; then
            COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        else
            COMPREPLY=($(compgen -W "list" -- "$cur"))
        fi
        return 0
    fi

    case "${COMP_WORDS[2]}" in
        list)
            if [[ "$cur" == -* ]]; then
                COMPREPLY=($(compgen -W "-h --help --json --no-project" -- "$cur"))
                return 0
            fi
            COMPREPLY=()
            ;;
        *)
            COMPREPLY=()
            ;;
    esac
}

_dbc_signing_key_completions() {
    local cur
    cur="${COMP_WORDS[COMP_CWORD]}"

    # If we're at position 2 (right after "signing-key"), suggest subcommands
    if [[ $COMP_CWORD -eq 2 ]]; then
        if [[ "$cur" == -* ]]; then
            COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        else
            COMPREPLY=($(compgen -W "list" -- "$cur"))
        fi
        return 0
    fi

    case "${COMP_WORDS[2]}" in
        list)
            if [[ "$cur" == -* ]]; then
                COMPREPLY=($(compgen -W "-h --help --json --no-project" -- "$cur"))
                return 0
            fi
            COMPREPLY=()
            ;;
        *)
            COMPREPLY=()
            ;;
    esac
}

_dbc_auth_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    # If we're at position 2 (right after "auth"), suggest subcommands
    if [[ $COMP_CWORD -eq 2 ]]; then
        if [[ "$cur" == -* ]]; then
            COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        else
            COMPREPLY=($(compgen -W "login logout license" -- "$cur"))
        fi
        return 0
    fi

    # Get the auth subcommand (second argument)
    local auth_subcommand="${COMP_WORDS[2]}"

    case "$auth_subcommand" in
        login)
            _dbc_auth_login_completions
            ;;
        logout)
            _dbc_auth_logout_completions
            ;;
        license)
            _dbc_auth_license_completions
            ;;
        *)
            COMPREPLY=()
            ;;
    esac
}

_dbc_auth_login_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    case "$prev" in
        --api-key)
            # API key should be provided by user, no completion
            COMPREPLY=()
            return 0
            ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --help --api-key" -- "$cur"))
        return 0
    fi

    # Registry URL completion (no specific completion available)
    COMPREPLY=()
}

_dbc_auth_logout_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --help --purge" -- "$cur"))
        return 0
    fi

    # Registry URL completion (no specific completion available)
    COMPREPLY=()
}

_dbc_auth_license_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    # If we're at position 3 (right after "license"), suggest subcommands
    if [[ $COMP_CWORD -eq 3 ]]; then
        if [[ "$cur" == -* ]]; then
            COMPREPLY=($(compgen -W "-h --help" -- "$cur"))
        else
            COMPREPLY=($(compgen -W "install" -- "$cur"))
        fi
        return 0
    fi

    local license_subcommand="${COMP_WORDS[3]}"

    case "$license_subcommand" in
        install)
            _dbc_auth_license_install_completions
            ;;
        *)
            COMPREPLY=()
            ;;
    esac
}

_dbc_auth_license_install_completions() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "-h --help --force" -- "$cur"))
        return 0
    fi

    # Complete .lic files
    COMPREPLY=($(compgen -f -X '!*.lic' -- "$cur"))
    if [[ -d "$cur" ]]; then
        COMPREPLY+=($(compgen -d -- "$cur"))
    fi
}

# Register the completion function
complete -F _dbc dbc

# ex: ts=4 sw=4 et filetype=sh
