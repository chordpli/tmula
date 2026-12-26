#!/usr/bin/env bash
# tmula-guard keeps an agent from sending load to somebody's real server. It looks at every
# shell command before it runs and blocks a call of tmula that sends requests
#   1. to a host that is neither this machine nor in a private network, or
#   2. to a place it can't tell, because the address or the file is a variable or missing.
# tmula asks the same question itself, but an agent can answer that with --yes.
#
# To open a host you may test:
#   - add it to a .tmula-allow file in the project, one host per line, or
#   - start Claude Code with TMULA_ALLOW_TARGET="staging.example.com" (or a list, or all).
#
# .claude/settings.json runs this. server/internal/repometa/guard_test.go tests it.
set -u
payload="$(cat)"

# Most commands have nothing to do with tmula.
case "$payload" in
  *tmula*) ;;
  *) exit 0 ;;
esac

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
printf '%s' "$payload" | python3 "$dir/tmula-guard.py" "${CLAUDE_PROJECT_DIR:-$PWD}"
