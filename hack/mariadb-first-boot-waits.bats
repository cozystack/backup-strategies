#!/usr/bin/env bats
# -----------------------------------------------------------------------------
# Contract: the Chainsaw op that runs a backup walkthrough must outlast the
# waits the walkthrough can sit in, because an op that runs out SIGKILLs the
# script and loses its error. The walkthroughs of the suites in MBW_SUITES wait
# for their HelmReleases with wait_hr_ready. Per suite, the op minus the
# HelmRelease waits it reaches, bucket included, must keep the remainder in
# MBW_SUITES; a wait the op never reaches, the mongodb target behind the
# SKIP_RESTORE=1 its op passes, is not counted. For mariadb the op minus the
# ceilings up to and including the source wait is held as well; extending that
# past the source wait would sum ceilings the script reaches only on the happy
# path. Every remainder sits at exactly its constant, so raising a wait without
# raising the op reds.
#
# How long each wait has to be is a separate contract and is not checked here:
# a wait must clear, by a start margin, the install timeout cozystack-api
# stamps on the release and the application chart's first-boot budget. Both
# are read from files of cozystack/cozystack, so that check lives there, in
# the file of the same name; "Sizing an HR-Ready budget" in its
# docs/agents/e2e-testing.md derives the numbers. This file holds the op to
# whatever the waits are.
#
# The errexit test reaches beyond the MBW_SUITES walkthrough waits:
# wait_hr_ready is defined once, in examples/backups/_lib/wait-helpers.sh, for
# every backup example, and that test runs its exit branches through the
# helpers run-all.sh sources. hack/backup-examples-shared-helpers.bats holds it
# to that one definition.
#
# No bats `run` or `$status`, and no setup/teardown: assertions are direct
# shell tests that exit non-zero, and the helpers below report through stdout
# only and never through an exit status.
#
# Run with: bats hack/mariadb-first-boot-waits.bats
# -----------------------------------------------------------------------------

load test_helper

MBW_SCRIPT="examples/backups/mariadb/run-all.sh"
MBW_SUITE="hack/e2e-chainsaw/backup-mariadb/chainsaw-test.yaml"
# Seconds the round-trip op must keep free after the ceilings up to and
# including the source wait. A ratchet on today's figure, not a derived bound:
# raise it deliberately, never let it fall.
MBW_OP_REMAINDER=870
# How many ceilings that prefix is made of: bucket release, two bucket fields,
# S3 preflight, source wait. Pinned exactly, because both ways of losing one shrink the sum
# and GROW the remainder, which is the loosening direction.
MBW_PREFIX_CEILINGS=5
# One row per suite: name | seconds the round-trip op must keep free once
# every HelmRelease wait it reaches, the bucket one included, is paid. The
# suite and op script paths follow from the name, and the waits are read from
# every examples/backups/<name>/*.sh rather than a listed subset, so a wait
# added in a new file joins the sum. The remainder is a ratchet on each op's
# figure from before its waits were raised to their present budgets, which that
# raise kept: raise it deliberately, never let it fall.
MBW_SUITES='mariadb|900
mongodb|1200
rabbitmq|900
clickhouse|2700
postgres|1980'

# Print one "<release-arg> <timeout>" line per wait_hr_ready call in $1 whose
# release argument starts with $2, compared as a literal string, or every call
# when $2 is `*`. A call that
# passes no timeout prints "default" for it, because the helper's own fallback
# then applies and the call site says nothing about the budget it accepted.
# With $3 = yes the read stops at the column-zero `if` that tests
# SKIP_RESTORE, which is where a walkthrough run with SKIP_RESTORE=1 exits. Any
# other mention -- a default assigned early, say -- must not stop it, or the
# waits after it drop out of the sum and the remainder grows. Comment lines
# need no filter: both patterns are anchored at column zero.
mbw_db_waits() {
  awk -v p="$2" -v stop="${3:-no}" '
        stop == "yes" && /^if[[:space:]].*SKIP_RESTORE/ { exit }
        /^wait_hr_ready[[:space:]]/ && (p == "*" || index($2, p) == 1) {
          print $2, ($3 == "" ? "default" : $3)
        }' "$1"
}

mbw_suite_row() {
  printf '%s\n' "$MBW_SUITES" | awk -F'|' -v s="$1" '$1 == s'
}

# Print every release argument wait_hr_ready is called with in $1, mariadb or
# not. Used to show the extractor above is selecting rather than matching
# everything.
mbw_all_waits() {
  grep -v '^[[:space:]]*#' "$1" \
    | awk '/^wait_hr_ready[[:space:]]/ { print $2 }'
}

# Print the seconds budget of every wait in $1 that runs up to and including the
# first mariadb wait_hr_ready, one per line. These are the ceilings the Chainsaw
# script op has to contain before the source instance can even fail: the bucket
# release, the two bucket fields, the S3 preflight and the source wait itself.
# Continuation lines are joined first, because two of the calls wrap.
#
# The waits are anchored at column zero: the flow of this script runs
# unindented, while an indented wait sits inside a helper definition --
# wait_app_grant_ready wraps one whose budget arrives in a variable, and reading
# it as part of the flow would count a ceiling that never runs there. The S3
# preflight is read at any indent, because it runs in the flow under the gate
# the Chainsaw op sets and is defined in a library, not here.
#
# A call whose last field is not a bare integer prints `skip` rather than
# nothing. Dropping it silently would shrink the sum, and a smaller sum makes
# the remainder guard MORE permissive -- the one direction a ratchet must never
# drift in. The caller treats any `skip` as a failure, so a wait that starts
# taking its budget from a variable or a default stops the contract instead of
# quietly loosening it.
mbw_prefix_ceilings() {
  grep -v '^[[:space:]]*#' "$1" \
    | awk '{ if (sub(/\\$/, "")) { buf = buf $0 " "; next }
             line = buf $0; buf = ""
             # The split below names an explicit regex separator rather than
             # using the default one, so trailing whitespace becomes an empty
             # final field and a perfectly literal budget reads as absent. That
             # is a false red on the kind of edit an editor makes by itself,
             # and a false red is cheapest to green by deleting the guard.
             sub(/[[:space:]]+$/, "", line)
             if (line ~ /^wait_hr_ready|^wait_for_field|^[[:space:]]*cozy_backup_access_preflight[[:space:]]/) {
               n = split(line, f, /[[:space:]]+/)
               if (f[n] ~ /^[0-9]+$/) print f[n]; else print "skip"
             }
             if (line ~ /^wait_hr_ready[[:space:]]+"mariadb-/) exit
           }'
}

# Print the seconds budget of the Chainsaw `- script:` op in $1 that runs the
# round-trip script $2, identified by what it RUNS rather than by how big it is.
# The mariadb suite has three ops with a minute timeout -- an 8m pre-clean,
# this one, and an 8m cleanup -- and taking the largest looks equivalent while
# the round-trip op is the largest. It is not: raising an unrelated op past it
# silently moves the ratchet onto the wrong number, in the loosening direction,
# and nothing reds.
# Selecting on the script it invokes cannot drift that way, because the identity
# does not depend on the values being compared.
#
# Comment lines are excluded from that match. The full path written into a
# comment inside an EARLIER op would move the measurement onto that op, and the
# ops ahead of each round-trip are far shorter than it, so the remainder
# would collapse and the tests below would fail loudly: the exclusion
# prevents a false red, not a silent pass.
mbw_suite_script_op() {
  awk -v s="$2" '
       /^[[:space:]]*-[[:space:]]+script:[[:space:]]*$/ { inop = 1; t = ""; next }
       inop && /^[[:space:]]*timeout:[[:space:]]*[0-9]+m[[:space:]]*$/ {
         match($0, /[0-9]+/); t = substr($0, RSTART, RLENGTH) * 60; next
       }
       inop && !/^[[:space:]]*#/ && index($0, s) {
         if (t != "") { print t; exit }
       }
       /^[[:space:]]*-[[:space:]]+[a-z]/ && !/script:/ { inop = 0 }
      ' "$1"
}

# Print "yes" when the `- script:` op in $1 runs $2 with SKIP_RESTORE=1 on the
# same command, continuation lines joined; "no" otherwise. Read from the op
# rather than listed per suite, so an op that stops passing it counts the
# waits past the skip again and its ratchet reds. Another command in the op
# carrying it must not count: that would drop waits the script still runs.
mbw_op_skips_restore() {
  awk -v s="$2" '
       function close_op() {
         if (inop && hit) { print (skip ? "yes" : "no"); done = 1; exit }
         inop = 0
       }
       /^[[:space:]]*-[[:space:]]+script:[[:space:]]*$/ { close_op(); inop = 1; hit = 0; skip = 0; next }
       /^[[:space:]]*-[[:space:]]+[a-z]/ && !/script:/ { close_op() }
       inop && !/^[[:space:]]*#/ {
         if (sub(/\\[[:space:]]*$/, "")) { buf = buf $0 " "; next }
         line = buf $0; buf = ""
         if (index(line, s)) {
           hit = 1
           if (line ~ /(^|[^A-Za-z0-9_])SKIP_RESTORE=1([^0-9]|$)/) skip = 1
         }
       }
       END { if (!done) { close_op(); if (!done) print "no" } }
      ' "$1"
}

# Print every reason the round-trip op of suite $1 fails to keep its MBW_SUITES
# remainder once the HelmRelease waits it reaches are paid; print nothing when
# it keeps it. A wait past a SKIP_RESTORE exit the op takes is not reached. The
# bucket wait counts: an op raised together with it must keep the remainder,
# not gain the raise as slack. $2 and $3 replace the suite file and the
# examples/backups/$1 directory, so a fixture can drive the whole check.
mbw_suite_slack_errors() {
  mbw_row=$(mbw_suite_row "$1")
  [ -n "$mbw_row" ] || { printf 'no MBW_SUITES row for %s\n' "$1"; return 0; }
  mbw_want=$(printf '%s\n' "$mbw_row" | cut -d'|' -f2)
  mbw_suite=${2:-hack/e2e-chainsaw/backup-$1/chainsaw-test.yaml}
  mbw_sdir=${3:-examples/backups/$1}
  mbw_script="$mbw_sdir/run-all.sh"
  mbw_op=$(mbw_suite_script_op "$mbw_suite" "$mbw_script")
  case "$mbw_op" in
    ''|*[!0-9]*)
      printf 'no timeout found on the op in %s that runs %s (got %s)\n' "$mbw_suite" "$mbw_script" "$mbw_op"
      return 0
      ;;
  esac
  mbw_skip=$(mbw_op_skips_restore "$mbw_suite" "$mbw_script")
  mbw_waits=
  for mbw_f in "$mbw_sdir"/*.sh; do
    mbw_waits="$mbw_waits$(mbw_db_waits "$mbw_f" '*' "$mbw_skip")
"
  done
  # A bucket wait that stops being read -- indented into an `if`, say --
  # shrinks the sum and widens the slack in silence.
  mbw_nb=$(printf '%s' "$mbw_waits" | grep -c '^"bucket-' || true)
  if [ "$mbw_nb" -ne 1 ]; then
    printf 'expected the %s op to reach exactly 1 bucket HelmRelease wait, found %s:\n%s\n' "$1" "$mbw_nb" "$mbw_waits"
    return 0
  fi
  mbw_sum=0
  mbw_list=
  for mbw_t in $(printf '%s' "$mbw_waits" | awk '{ print $NF }'); do
    case "$mbw_t" in
      *[!0-9]*)
        printf 'a %s wait the op reaches states no literal budget (%s); the sum would shrink, which loosens this guard\n' "$1" "$mbw_t"
        return 0
        ;;
    esac
    mbw_sum=$(( mbw_sum + mbw_t ))
    mbw_list="$mbw_list $mbw_t"
  done
  mbw_slack=$(( mbw_op - mbw_sum ))
  if [ "$mbw_slack" -lt "$mbw_want" ]; then
    printf 'the %s round-trip op (%ss) leaves %ss once the HelmRelease waits it reaches (%s, SKIP_RESTORE=1 passed: %s) are paid\n' \
      "$1" "$mbw_op" "$mbw_slack" "${mbw_list# }" "$mbw_skip"
    printf 'that is below the %ss MBW_SUITES reserves for the rest of the flow; a wait was raised or the op was lowered\n' "$mbw_want"
    printf 'the fix is the op in the same change -- not lowering the remainder -- or a late failure is SIGKILLed instead of reported\n'
  fi
}

@test "the prefix extractor reports a wait it cannot parse instead of dropping it" {
    # The `skip` branch has no live trigger: every prefix call in the script
    # states a literal today, so removing the branch leaves the whole file green.
    # It guards a future state, and a guard against a future state can only be
    # pinned by a fixture. The direction matters -- a dropped ceiling shrinks the
    # sum and LOOSENS the remainder ratchet, so silence here is worse than a
    # false red.
    mbw_tmp=$(mktemp)
    {
        printf 'wait_hr_ready "bucket-x" 300\n'
        printf 'wait_for_field foo bar baz qux "$NAMESPACE" "$some_variable"\n'
        printf 'wait_hr_ready "mariadb-src" 660\n'
    } > "$mbw_tmp"
    mbw_out=$(mbw_prefix_ceilings "$mbw_tmp" | tr '\n' ' ')
    rm -f "$mbw_tmp"
    [ "$mbw_out" = "300 skip 660 " ] || {
        echo "expected '300 skip 660 ', got: '${mbw_out}'" >&2
        exit 1
    }

    # And an indented call belongs to a helper definition, not to the flow.
    mbw_tmp=$(mktemp)
    {
        printf 'wait_app_grant_ready() {\n'
        printf '    wait_for_field grants.k8s.mariadb.com "$cr" x y "$ns" "$timeout"\n'
        printf '}\n'
        printf 'wait_hr_ready "bucket-x" 300\n'
        printf 'wait_hr_ready "mariadb-src" 660\n'
    } > "$mbw_tmp"
    mbw_out=$(mbw_prefix_ceilings "$mbw_tmp" | tr '\n' ' ')
    rm -f "$mbw_tmp"
    [ "$mbw_out" = "300 660 " ] || {
        echo "an indented call inside a helper was read as flow: '${mbw_out}', expected '300 660 '" >&2
        exit 1
    }

    # The S3 preflight is the exception: it runs in the flow, indented only
    # because it sits under the COZY_E2E_BACKUP_PREFLIGHT gate the Chainsaw op
    # sets, so its ceiling is part of what the op has to contain.
    mbw_tmp=$(mktemp)
    {
        printf 'wait_hr_ready "bucket-x" 300
'
        printf 'if [[ "${COZY_E2E_BACKUP_PREFLIGHT:-0}" == "1" ]]; then
'
        printf '    cozy_backup_access_preflight "$NAMESPACE" "bucket-x-u" 90
'
        printf 'fi
'
        printf 'wait_hr_ready "mariadb-src" 660
'
    } > "$mbw_tmp"
    mbw_out=$(mbw_prefix_ceilings "$mbw_tmp" | tr '\n' ' ')
    rm -f "$mbw_tmp"
    [ "$mbw_out" = "300 90 660 " ] || {
        echo "the gated S3 preflight was dropped from the prefix: '${mbw_out}', expected '300 90 660 '" >&2
        exit 1
    }
}

@test "the op is identified by the script it runs, not by being the largest" {
    # The live tree cannot separate the two rules: the round-trip op IS the
    # largest today, so selecting on size and selecting on identity agree, and a
    # fixture is the only thing that can tell them apart. The fixture puts a
    # bigger unrelated op first, which is the only state in which selecting by
    # size and selecting by identity disagree.
    mbw_tmp=$(mktemp)
    {
        printf '  - script:\n      timeout: 60m\n      content: |\n        echo unrelated\n'
        printf '  - script:\n      timeout: 42m\n      content: |\n        examples/backups/mariadb/run-all.sh\n'
    } > "$mbw_tmp"
    mbw_got=$(mbw_suite_script_op "$mbw_tmp" examples/backups/mariadb/run-all.sh)
    rm -f "$mbw_tmp"
    [ "$mbw_got" = "2520" ] || {
        echo "with a larger unrelated op present the helper returned '${mbw_got}', expected 2520" >&2
        exit 1
    }

    # And it must not return the unrelated op's budget when the round-trip op is
    # absent: reporting a number for a suite that does not run the script would
    # make the ratchet measure something with no relation to it at all.
    mbw_tmp=$(mktemp)
    printf '  - script:\n      timeout: 60m\n      content: |\n        echo unrelated\n' > "$mbw_tmp"
    mbw_got=$(mbw_suite_script_op "$mbw_tmp" examples/backups/mariadb/run-all.sh)
    rm -f "$mbw_tmp"
    [ -z "$mbw_got" ] || {
        echo "with no round-trip op the helper returned '${mbw_got}', expected nothing" >&2
        exit 1
    }

    # The SKIP_RESTORE reading, one fixture per branch of the reader. Only
    # mongodb passes it, on the same line as the script, so the live tree
    # exercises none of the refusals.
    mbw_tmp=$(mktemp)
    mbw_fail=
    mbw_sk() {
        mbw_want=$1 mbw_why=$2; shift 2
        printf '%s\n' "$@" > "$mbw_tmp"
        mbw_got=$(mbw_op_skips_restore "$mbw_tmp" x/run-all.sh)
        [ "$mbw_got" = "$mbw_want" ] || mbw_fail="$mbw_fail
${mbw_why}: got '${mbw_got}', expected ${mbw_want}"
    }
    mbw_sk yes 'skip on the command that runs the script' \
        '  - script:' '      content: |' '        SKIP_RESTORE=1 x/run-all.sh'
    mbw_sk yes 'skip on a continued line of that command' \
        '  - script:' '      content: |' '        SKIP_RESTORE=1 \' '          x/run-all.sh'
    mbw_sk no 'skip on another command in the op' \
        '  - script:' '      content: |' '        SKIP_RESTORE=1 other' '        x/run-all.sh'
    mbw_sk no 'skip in a comment' \
        '  - script:' '      content: |' '        # SKIP_RESTORE=1 x/run-all.sh' '        x/run-all.sh'
    mbw_sk no 'a longer variable name ending in SKIP_RESTORE' \
        '  - script:' '      content: |' '        MY_SKIP_RESTORE=1 x/run-all.sh'
    mbw_sk no 'a value other than 1' \
        '  - script:' '      content: |' '        SKIP_RESTORE=10 x/run-all.sh'
    mbw_sk no 'skip only in a later op running the script' \
        '  - script:' '      content: |' '        x/run-all.sh' \
        '  - script:' '      content: |' '        SKIP_RESTORE=1 x/run-all.sh'
    mbw_sk no 'skip only in a later non-script item' \
        '  - script:' '      content: |' '        x/run-all.sh' \
        '  - description: cleanup' '    content: |' '        SKIP_RESTORE=1 x/run-all.sh'
    mbw_sk no 'no op runs the script' \
        '  - script:' '      content: |' '        SKIP_RESTORE=1 other'
    rm -f "$mbw_tmp"
    [ -z "$mbw_fail" ] || { printf '%s\n' "$mbw_fail" >&2; exit 1; }
}

@test "the timeout dump survives the errexit its own caller sets" {
    # The only behavioural test here, and it exists because a static check
    # cannot see this class at all. wait_hr_ready's timeout branch reads the
    # release into variables, and under the caller's `set -e` an assignment
    # takes its command substitution's exit status, so a read that fails kills
    # the script AT the assignment: no dump, no return, and the diagnostic dies
    # in the case it was added for.
    #
    # Run in a subshell with the SAME options run-all.sh sets. A weaker set --
    # `set -u` without errexit, say -- cannot observe this at all: the failing
    # assignment is only fatal when errexit is live, so a check that omits it
    # reports the branch working while production dies at that line.
    #
    # Each arm stubs kubectl for one of the answers the branch must tell apart,
    # and discriminates on the QUERY rather than answering everything alike: a
    # stub that returns the same string to every call makes the conditions dump
    # emit it too, and an assertion on it would then pass with the branch it
    # names deleted.
    # Sourced the way run-all.sh sources it, so the shared body is reached
    # through the walkthrough's own helpers rather than loaded directly.
    for mbw_helper in examples/backups/mariadb/00-helpers.sh; do
    # Run under bash EXPLICITLY, with the options set inside it: run-all.sh
    # and the helpers are #!/bin/bash, and the branch under test is only fatal
    # with the script's own errexit live.
    #
    # First arm: kubectl cannot answer at all. Its own message has to reach the
    # output, and the branch must not report the release as absent, because it
    # does not know that.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        kubectl() { echo "the server is currently unable to handle the request" >&2; return 1; }
        wait_hr_ready "nosuch" 0 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"could not look up HelmRelease/nosuch"*"unable to handle the request"*) ;;
      *)
        echo "$mbw_helper: a kubectl that cannot answer is not reported as such, with its own message" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac
    case "$mbw_out" in
      *"never appeared"*|*"(none recorded)"*)
        echo "$mbw_helper: a kubectl that cannot answer is reported as a verdict about the release" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Second arm: kubectl answers, and the release is not there. The stub
    # answers as kubectl does, NotFound and exit 1 unless --ignore-not-found is
    # passed, so a lookup that drops the flag reads as a failed one here too,
    # and prints a warning on stderr, which must not read as a release found.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        kubectl() {
            case "$*" in
              *--ignore-not-found*) echo "Warning: a notice on stderr" >&2; return 0 ;;
            esac
            echo "Error from server (NotFound): helmreleases \"nosuch\" not found" >&2
            return 1
        }
        wait_hr_ready "nosuch" 0 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"HelmRelease/nosuch never appeared in unit"*) ;;
      *)
        echo "$mbw_helper: an absent release is not reported as never having appeared" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Third arm: the release was there and is gone by the deadline, which is
    # not "never appeared". The stub reads the helper's own `elapsed` through
    # bash's dynamic scoping, because the lookup runs in a command substitution
    # and a counter the stub kept for itself would not survive it.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        sleep() { :; }
        kubectl() {
            case "$*" in
              *"-o name"*) [ "$elapsed" -eq 0 ] && echo "helmrelease.helm.toolkit.fluxcd.io/nosuch" ;;
            esac
            return 0
        }
        wait_hr_ready "nosuch" 5 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"HelmRelease/nosuch was deleted from unit"*) ;;
      *)
        echo "$mbw_helper: a release deleted while waiting is not reported as deleted" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Fourth arm: the release was there all along and only the last lookup
    # failed. That failure is reported, and the dump still runs, because it is
    # what the release has to say.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        sleep() { :; }
        kubectl() {
            case "$*" in
              *"-o name"*)
                if [ "$elapsed" -eq 0 ]; then echo "helmrelease.helm.toolkit.fluxcd.io/nosuch"; return 0; fi
                echo "connection reset by peer" >&2; return 1 ;;
              *.reason*) printf "  Ready=False (Progressing): install in progress\n" ;;
            esac
            return 0
        }
        wait_hr_ready "nosuch" 5 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"connection reset by peer"*"Ready=False (Progressing)"*) ;;
      *)
        echo "$mbw_helper: a failed last lookup on a release seen earlier skips the dump" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Fifth arm: the release exists and has no history yet. kubectl defaults
    # --allow-missing-template-keys to true, so the history read prints nothing
    # and exits 0, and the branch has to say so rather than print a blank.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        kubectl() {
            case "$*" in
              *"-o name"*) echo "helmrelease.helm.toolkit.fluxcd.io/nosuch" ;;
            esac
            return 0
        }
        wait_hr_ready "nosuch" 0 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"(none recorded)"*) ;;
      *)
        echo "$mbw_helper: an existing release with empty history did not reach the history line" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Sixth arm: the release exists and the history read fails. That is not
    # "none recorded", and kubectl's own message has to reach the output.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        kubectl() {
            case "$*" in
              *"-o name"*) echo "helmrelease.helm.toolkit.fluxcd.io/nosuch" ;;
              *status.history*) echo "history read refused" >&2; return 1 ;;
            esac
            return 0
        }
        wait_hr_ready "nosuch" 0 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"history read refused"*"history: kubectl could not read it"*) ;;
      *)
        echo "$mbw_helper: a failed history read is not reported as one, with kubectl's message" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Seventh arm: history PRESENT. Every arm above lands outside the printf that
    # actually emits the history, so without this one the whole conditional
    # could be replaced by the bare "(none recorded)" line with every test here
    # still green.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        kubectl() {
            case "$*" in
              *"-o name"*) echo "helmrelease.helm.toolkit.fluxcd.io/nosuch" ;;
              *status.history*) printf "  history: deployed 1.2.3 2026-01-01T00:00:00Z\n" ;;
              # Matched on `.reason`, which the every-condition query asks for
              # and a single-Ready-message query does not, so reverting that
              # jsonpath falls through to nothing and the assertion fails: a
              # stub can be told to return anything, but it cannot be asked the
              # old question and answer the new one.
              *.reason*) printf "  Ready=False (Progressing): install in progress\n" ;;
            esac
            return 0
        }
        wait_hr_ready "nosuch" 0 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"history: deployed 1.2.3"*) ;;
      *)
        echo "$mbw_helper: a release WITH history did not reach the printf branch" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac
    case "$mbw_out" in
      *"Ready=False (Progressing)"*) ;;
      *)
        echo "$mbw_helper: the timeout branch did not ask for every condition with its reason" >&2
        echo "a single-Ready-message query loses the reason a failing install records" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac

    # Eighth arm: Stalled. The terminal exit takes the same dump as the
    # timeout, since the Ready message alone may already describe a retry
    # rather than the failure. A zero budget cannot tell this exit from the
    # timeout one, so the budget here is large and `sleep` fails the run:
    # only the Stalled exit can end the wait.
    mbw_out=$(bash -c '
        set -euo pipefail
        NAMESPACE=unit
        # shellcheck disable=SC1090
        . "$1"
        kubectl() {
            case "$*" in
              *"-o name"*) echo "helmrelease.helm.toolkit.fluxcd.io/nosuch" ;;
              *Stalled*) printf "True" ;;
              *status.history*) printf "  history: failed 1.2.3 2026-01-01T00:00:00Z\n" ;;
              *.reason*) printf "  Stalled=True (RetriesExceeded): install failed\n" ;;
              *) : ;;
            esac
            return 0
        }
        sleep() { echo "slept: the Stalled exit did not fire" >&2; exit 3; }
        wait_hr_ready "nosuch" 3600 2>&1
    ' _ "$mbw_helper") || true
    case "$mbw_out" in
      *"is Stalled (terminal)"*"Stalled=True (RetriesExceeded)"*"history: failed 1.2.3"*) ;;
      *)
        echo "$mbw_helper: a Stalled release did not get the conditions and history dump" >&2
        printf '%s\n' "$mbw_out" >&2
        exit 1
        ;;
    esac
    done

}

@test "a trailing space does not turn a literal budget into skip" {
    # The extractor splits on an explicit regex, so whitespace at end of line
    # becomes an empty final field. Pinned against a fixture rather than the
    # tree, because the tree has no such line -- and if one ever appears, this
    # test is what says the contract still reads it rather than reporting a
    # budget that is not there.
    mbw_out=$(printf 'wait_hr_ready "bucket-x" 300   \nwait_hr_ready "mariadb-src" 660\n' | mbw_prefix_ceilings -)
    mbw_want="300
660"
    [ "$mbw_out" = "$mbw_want" ] || {
        echo "trailing whitespace changed the extraction:" >&2
        printf 'got:\n%s\nwant:\n%s\n' "$mbw_out" "$mbw_want" >&2
        exit 1
    }
    # The skip path still has to work: a budget that is genuinely not a literal
    # must still stop the contract rather than be silently dropped.
    mbw_out=$(printf 'wait_hr_ready "bucket-x" "$SOME_VAR"\nwait_hr_ready "mariadb-src" 660\n' | mbw_prefix_ceilings -)
    case "$mbw_out" in
      skip*) ;;
      *) echo "a non-literal budget no longer reports skip; got: ${mbw_out}" >&2; exit 1 ;;
    esac
}

@test "the round-trip op keeps its remainder over the ceilings up to the source wait" {
    # A wait raised to clear a higher floor -- the release's install timeout
    # going up in cozystack-api, say -- is a raise the op then has to absorb,
    # or a late failure is SIGKILLed instead of reported.
    #
    # What is pinned is the REMAINDER, not the sum. "The op exceeds the ceilings
    # up to and including the source wait" is the obvious form and it is vacuous here: at
    # 2880 against 2010 it holds, and it still holds after the source wait goes
    # to 960s (2880 against 2310) -- which is exactly the case that must not
    # pass. The remainder is what the flow spends on everything the ceilings do not name,
    # and a raise paid out of it is precisely the silent breach.
    #
    # The slack is zero today: 2880 - 2010 is exactly MBW_OP_REMAINDER, so the
    # next raise anywhere in the prefix reds this immediately. That is the
    # intent, not an accident of the numbers.
    #
    # MBW_OP_REMAINDER is a ratchet on that stated figure, not a derived bound:
    # nothing in the tree can compute what the applies and the secret
    # materialisation need. It may be raised deliberately; it may not fall.
    mbw_ceilings=$(mbw_prefix_ceilings "$MBW_SCRIPT")
    case "$mbw_ceilings" in
      '') echo "no wait ceilings found up to the source wait in $MBW_SCRIPT" >&2; exit 1 ;;
    esac
    case "$mbw_ceilings" in
      *skip*)
        echo "a wait up to and including the source wait states no literal budget:" >&2
        printf '%s\n' "$mbw_ceilings" >&2
        echo "the sum below would silently shrink, which loosens the ratchet" >&2
        exit 1
        ;;
    esac
    # The `skip` branch above closes one route to a shrunk sum, a budget that
    # stops being a literal. This closes the other: the extractor anchors at
    # column zero, so indenting a flow call -- wrapping it in an `if` or a retry
    # loop -- drops its ceiling silently, shrinking the sum and growing the
    # remainder, which the ratchet below would pass.
    mbw_count=$(printf '%s\n' "$mbw_ceilings" | wc -l | tr -d ' ')
    [ "$mbw_count" -eq "$MBW_PREFIX_CEILINGS" ] || {
        echo "found ${mbw_count} prefix ceilings up to and including the source wait, expected ${MBW_PREFIX_CEILINGS}:" >&2
        printf '%s\n' "$mbw_ceilings" >&2
        echo "a lost ceiling shrinks the sum and loosens the remainder ratchet; a new one needs the remainder re-derived" >&2
        exit 1
    }
    mbw_sum=0
    for mbw_c in $mbw_ceilings; do mbw_sum=$(( mbw_sum + mbw_c )); done
    [ "$mbw_sum" -ge 600 ] || {
        echo "prefix ceilings sum to ${mbw_sum}s, too small to be the real set; the extractor is reading the wrong lines" >&2
        exit 1
    }
    mbw_op=$(mbw_suite_script_op "$MBW_SUITE" "$MBW_SCRIPT")
    case "$mbw_op" in
      ''|*[!0-9]*)
        echo "no script-op timeout found in $MBW_SUITE (got '${mbw_op}')" >&2
        exit 1
        ;;
    esac
    mbw_remainder=$(( mbw_op - mbw_sum ))
    [ "$mbw_remainder" -ge "$MBW_OP_REMAINDER" ] || {
        echo "the round-trip op leaves ${mbw_remainder}s after the ${mbw_sum}s of ceilings ahead of and including the source wait" >&2
        echo "ceilings: $(printf '%s ' $mbw_ceilings)" >&2
        echo "that is below the ${MBW_OP_REMAINDER}s this file reserves for the applies and the secret materialisation" >&2
        echo "three edits reach this state: a ceiling up to and including the source wait was raised, one was added, or the op was lowered" >&2
        echo "the fix is whichever of those you meant, plus the op in the same change -- not raising MBW_OP_REMAINDER" >&2
        echo "a wait was raised without the op absorbing it, and a late failure is now SIGKILLed with the process group instead of reported" >&2
        exit 1
    }
}

@test "the per-suite op check refuses each way an op falls short" {
    # Every live remainder sits at exactly its constant and only mongodb skips,
    # so a threshold, a skip passed where none is, or an early SKIP_RESTORE
    # mention stopping the read could each slip in with the tree green. The
    # mariadb row wants 900s; the waits below total 1620s, or 960s when the
    # read stops at the skip.
    mbw_dir=$(mktemp -d)
    mbw_fail=
    printf '%s\n' 'wait_hr_ready "bucket-${B}" 300' 'SKIP_RESTORE="${SKIP_RESTORE:-0}"' \
        'wait_hr_ready "mariadb-${SRC}" 660' 'if [[ "${SKIP_RESTORE:-0}" == "1" ]]; then' '    exit 0' 'fi' \
        'wait_hr_ready "mariadb-${DST}" 660' > "$mbw_dir/run-all.sh"
    mbw_mkop() { printf '  - script:\n      timeout: %s\n      content: |\n        %s%s/run-all.sh\n' "$1" "$2" "$mbw_dir" > "$mbw_dir/suite.yaml"; }
    mbw_mkop 42m ''
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    [ -z "$mbw_got" ] || mbw_fail="an op leaving exactly 900s was refused: ${mbw_got}"
    mbw_mkop 41m ''
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    case "$mbw_got" in *"leaves 840s"*) ;; *) mbw_fail="$mbw_fail
an op 60s short, with no skip, was not refused: '${mbw_got}'" ;; esac
    mbw_mkop 31m 'SKIP_RESTORE=1 '
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    [ -z "$mbw_got" ] || mbw_fail="$mbw_fail
a skipping op leaving exactly 900s was refused: ${mbw_got}"
    mbw_mkop 30m 'SKIP_RESTORE=1 '
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    case "$mbw_got" in *"leaves 840s"*) ;; *) mbw_fail="$mbw_fail
a skipping op 60s short was not refused, or the read stopped before the source wait: '${mbw_got}'" ;; esac
    # A bucket wait that is not read, or has no budget, would leave the sum
    # 300s short with nothing else to notice.
    mbw_mkop 42m ''
    printf '%s\n' '    wait_hr_ready "bucket-${B}" 300' 'wait_hr_ready "mariadb-${SRC}" 660' \
        'wait_hr_ready "mariadb-${DST}" 660' > "$mbw_dir/run-all.sh"
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    case "$mbw_got" in *"exactly 1 bucket"*) ;; *) mbw_fail="$mbw_fail
an indented bucket wait was not refused: '${mbw_got}'" ;; esac
    printf '%s\n' 'wait_hr_ready "bucket-${B}"' 'wait_hr_ready "mariadb-${SRC}" 660' \
        'wait_hr_ready "mariadb-${DST}" 660' > "$mbw_dir/run-all.sh"
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    case "$mbw_got" in *"states no literal budget"*) ;; *) mbw_fail="$mbw_fail
a bucket wait with no budget was not refused: '${mbw_got}'" ;; esac
    mbw_got=$(mbw_suite_slack_errors nosuch "$mbw_dir/suite.yaml" "$mbw_dir")
    case "$mbw_got" in *"no MBW_SUITES row"*) ;; *) mbw_fail="$mbw_fail
a suite with no row was not refused: '${mbw_got}'" ;; esac
    printf '  - script:\n      content: |\n        %s/run-all.sh\n' "$mbw_dir" > "$mbw_dir/suite.yaml"
    mbw_got=$(mbw_suite_slack_errors mariadb "$mbw_dir/suite.yaml" "$mbw_dir")
    case "$mbw_got" in *"no timeout found"*) ;; *) mbw_fail="$mbw_fail
an op with no timeout was not refused: '${mbw_got}'" ;; esac
    rm -rf "$mbw_dir"
    [ -z "$mbw_fail" ] || { printf '%s\n' "$mbw_fail" >&2; exit 1; }
}

@test "the mariadb round-trip op keeps its slack once the waits it reaches are paid" {
    mbw_err=$(mbw_suite_slack_errors mariadb)
    [ -z "$mbw_err" ] || { printf '%s\n' "$mbw_err" >&2; exit 1; }
}

@test "the mongodb round-trip op keeps its slack once the waits it reaches are paid" {
    mbw_err=$(mbw_suite_slack_errors mongodb)
    [ -z "$mbw_err" ] || { printf '%s\n' "$mbw_err" >&2; exit 1; }
}

@test "the postgres round-trip op keeps its slack once the waits it reaches are paid" {
    mbw_err=$(mbw_suite_slack_errors postgres)
    [ -z "$mbw_err" ] || { printf '%s\n' "$mbw_err" >&2; exit 1; }
}

@test "the rabbitmq round-trip op keeps its slack once the waits it reaches are paid" {
    mbw_err=$(mbw_suite_slack_errors rabbitmq)
    [ -z "$mbw_err" ] || { printf '%s\n' "$mbw_err" >&2; exit 1; }
}

@test "the clickhouse round-trip op keeps its slack once the waits it reaches are paid" {
    mbw_err=$(mbw_suite_slack_errors clickhouse)
    [ -z "$mbw_err" ] || { printf '%s\n' "$mbw_err" >&2; exit 1; }
}

@test "the extractor rejects a mariadb wait that states no timeout" {
    # The helper's own fallback is 300s, below any realistic budget, so a call
    # site that omits the argument must not read as compliant. Checked against
    # a fixture: the real script is expected to state its budgets, so this
    # branch of the contract has no cover in the tree itself.
    mbw_tmp=$(mktemp)
    printf 'wait_hr_ready "mariadb-${MARIADB_SRC_NAME}"\n' > "$mbw_tmp"
    mbw_out=$(mbw_db_waits "$mbw_tmp" '"mariadb-')
    rm -f "$mbw_tmp"
    [ "$mbw_out" = '"mariadb-${MARIADB_SRC_NAME}" default' ] || {
        echo "expected the timeout to be reported as 'default', got: ${mbw_out}" >&2
        exit 1
    }
}

@test "the extractor selects mariadb waits and leaves the others alone" {
    # The example also waits for the Bucket release. The op checks count that
    # wait, as a ceiling the op has to contain; a selection by release prefix
    # must not pick it up.
    mbw_all=$(mbw_all_waits "$MBW_SCRIPT")
    printf '%s\n' "$mbw_all" | grep -q '^"bucket-' || {
        echo "expected $MBW_SCRIPT to wait for a bucket release; the fixture this test reasons about is gone" >&2
        printf '%s\n' "$mbw_all" >&2
        exit 1
    }
    mbw_selected=$(mbw_db_waits "$MBW_SCRIPT" '"mariadb-')
    # `if !` rather than `grep -q ... && { ... }`: the latter evaluates to the
    # grep's own status when it does not match, which under set -e ends the test
    # unless a trailing `exit 0` follows it -- and that terminator silently makes
    # anything appended below it dead code.
    if printf '%s\n' "$mbw_selected" | grep -q 'bucket-'; then
        echo "the mariadb extractor picked up a non-mariadb release:" >&2
        printf '%s\n' "$mbw_selected" >&2
        exit 1
    fi
}
