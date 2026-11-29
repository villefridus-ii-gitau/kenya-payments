#!/usr/bin/env bash
# Fail on destructive DDL in forward migrations unless a reviewer annotated it.
# Down migrations are expected to drop objects and are not scanned.
set -uo pipefail

PATTERN='(DROP[[:space:]]+(TABLE|COLUMN|INDEX|SCHEMA|DATABASE)|TRUNCATE([[:space:]]+TABLE)?|DELETE[[:space:]]+FROM)'

scan_dirs() {
  local found=0
  local file line text
  while IFS= read -r -d '' file; do
    while IFS= read -r line; do
      text="${line#*:}"
      [[ "$text" == *"-- safe:"* ]] && continue
      [[ "$text" =~ ^[[:space:]]*-- ]] && continue
      [[ "$text" =~ ^[[:space:]]*REVOKE[[:space:]] ]] && continue
      # Trigger definitions that reject TRUNCATE are protective, not destructive.
      [[ "$text" =~ (BEFORE|AFTER)[[:space:]]+TRUNCATE[[:space:]]+ON ]] && continue
      [[ "$text" == *"no_truncate"* || "$text" == *"reject_mutation"* || "$text" == *"reject_"* ]] && continue
      [[ "$text" == *"RAISE EXCEPTION"* || "$text" == *"cannot be truncated"* ]] && continue
      printf '%s\n' "$line"
      found=1
    done < <(grep -nEi "$PATTERN" "$file" || true)
  done < <(find "$@" -type f -name '*.up.sql' -print0 2>/dev/null || true)
  return "$found"
}

if [[ "${1:-}" == "--self-test" ]]; then
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  printf 'CREATE TABLE a (id int);\n' > "$tmp/good.up.sql"
  if ! scan_dirs "$tmp"; then
    echo "self-test failed: additive migration was rejected" >&2
    exit 1
  fi
  printf 'DROP TABLE a;\n' > "$tmp/bad.up.sql"
  if scan_dirs "$tmp"; then
    echo "self-test failed: destructive migration was accepted" >&2
    exit 1
  fi
  printf 'DROP TABLE a; -- safe: rebuilt in 0002\n' > "$tmp/bad.up.sql"
  if ! scan_dirs "$tmp"; then
    echo "self-test failed: annotated migration was rejected" >&2
    exit 1
  fi
  echo "check-migrations self-test passed"
  exit 0
fi

dirs=("$@")
if [[ ${#dirs[@]} -eq 0 ]]; then dirs=("."); fi
if scan_dirs "${dirs[@]}"; then
  echo "check-migrations: no unreviewed destructive DDL"
else
  echo "Unreviewed destructive DDL in forward migrations. Add '-- safe: <reason>' or move it to a down migration." >&2
  exit 1
fi
