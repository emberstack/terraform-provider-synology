#!/usr/bin/env bash
#
# Fails when a change adds an IPv4 address or an e-mail address that may name a
# real network or person. This repository is public, and a tag keeps what it
# holds for good. IPv6 addresses are not looked for, and host, account and
# shared-folder names have no pattern to look for: those stay with the reader.
#
#   scan-diff.sh <base>          what the working tree adds, untracked files too
#   scan-diff.sh <base> <head>   what <head> adds, as CI runs it
#
# It prints where a match is, never the match: CI logs are public as well.
# Use the ranges and domains below in tests and examples. An address that has to
# be real, such as one DSM itself uses, goes in the lists with its reason.

set -euo pipefail

base=${1:?usage: scan-diff.sh <base> [<head>]}
head=${2:-}

cd "$(git rev-parse --show-toplevel)"

# Otherwise the `git diff` below fails after awk has printed the line of a clean
# scan.
# ^{commit}, because a full SHA passes --verify even when the object is missing.
for rev in "$base" ${head:+"$head"}; do
  if ! git rev-parse --verify --quiet "${rev}^{commit}" > /dev/null; then
    echo "scan-diff.sh: '${rev}' names no commit in this checkout; nothing was scanned." >&2
    exit 2
  fi
done

added() {
  git -c core.quotePath=false diff --no-color --no-ext-diff --unified=0 "$base" ${head:+"$head"} --
  if [ -z "$head" ]; then
    # An untracked file as a diff that adds every line. git diff --no-index
    # exits with 1 when the files differ, which they always do.
    git ls-files -z --others --exclude-standard |
      while IFS= read -r -d '' file; do
        git -c core.quotePath=false diff --no-color --no-ext-diff --unified=0 --no-index -- /dev/null "$file" || [ $? -eq 1 ]
      done
  fi
}

# No {n} intervals: the runner's awk may be a mawk without them.
added | awk '
  function allowed_ip(ip,   o) {
    split(ip, o, ".")
    # Four numbers that are no address, such as a package version.
    if (o[1] > 255 || o[2] > 255 || o[3] > 255 || o[4] > 255) return 1
    # Documentation (RFC 5737), loopback, unspecified, netmasks.
    if (ip ~ /^(192\.0\.2|198\.51\.100|203\.0\.113)\./) return 1
    if (o[1] == 127 || o[1] == 255 || ip == "0.0.0.0") return 1
    # Docker'"'"'s default bridge. Tests also use it for an address the write guard
    # has to refuse.
    if (ip ~ /^172\.17\.0\./) return 1
    # Next to a documentation range: the write guard has to refuse it (guard_checks_test.go).
    if (ip == "192.0.3.1") return 1
    return 0
  }

  function allowed_mail(mail,   host) {
    host = tolower(substr(mail, index(mail, "@") + 1))
    # A version, as in module@v1.2.3: no top-level domain starts with a digit.
    if (host ~ /\.[0-9][^.]*$/) return 1
    # Reserved names (RFC 2606, RFC 6761).
    if (host ~ /(^|\.)example\.(com|net|org)$/ || host ~ /\.(example|test|invalid|localhost)$/) return 1
    # The suffix of OpenSSH cipher and MAC names, and GitHub noreply addresses.
    if (host == "openssh.com" || host == "users.noreply.github.com") return 1
    return 0
  }

  function report(what) {
    printf "%s:%d: adds %s\n", file, line, what
    found = 1
  }

  # The headers of a file end at its first hunk; after that a line starting
  # "+++" is content.
  /^diff --git / { header = 1; next }
  header && /^\+\+\+ / { file = $0; sub(/^\+\+\+ (b\/)?/, "", file); sub(/\t$/, "", file); next }
  /^@@ / { header = 0; split($3, at, ","); line = substr(at[1], 2) - 1; next }
  header || !/^\+/ { next }

  {
    line++

    rest = " " substr($0, 2) " "
    while (match(rest, /[^0-9A-Za-z.][0-9]+\.[0-9]+\.[0-9]+\.[0-9]+[^0-9]/)) {
      ip = substr(rest, RSTART + 1, RLENGTH - 2)
      after = substr(rest, RSTART + RLENGTH - 1, 2)
      if (after !~ /^\.[0-9]/ && !allowed_ip(ip)) report("an IPv4 address outside the documentation ranges")
      rest = substr(rest, RSTART + RLENGTH - 1)
    }

    rest = $0
    while (match(rest, /[0-9A-Za-z._%+-]+@[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)+/)) {
      if (!allowed_mail(substr(rest, RSTART, RLENGTH))) report("an e-mail address outside the example domains")
      rest = substr(rest, RSTART + RLENGTH)
    }
  }

  END {
    if (found) {
      print "Use the ranges and domains .github/scripts/scan-diff.sh names, or add the value there with a reason."
      exit 1
    }
    print "No IPv4 address outside the documentation ranges, no e-mail address outside the example domains."
  }
'
