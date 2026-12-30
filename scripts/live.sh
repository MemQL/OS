#!/usr/bin/env bash
# Runs the live Deployables cases against the locally built nodes and a fresh database.
#
# MEMQL_DATABASE_DSN names an empty database to use, as a superuser, for tests
# make others beside it: some forty where the answers are asked. Unset, a
# throwaway one is started from the engine's database image (LIVE_DB_IMAGE) on a
# free local port and removed at the end, as the engine's own tests start theirs.
#
# LIVE_RUN names the tests to run, as a pattern of go test -run, in tests/live,
# in fleet, in interface/standin and in email; unset, every live case runs.
#
# LIVE_KEEP_LOGS, when set, keeps the nodes' logs and names their folder.
#
# Usage: scripts/live.sh            (through `make test-live`)
#        scripts/live.sh answers    (through `make answers`)
set -euo pipefail

readonly IMAGE="${LIVE_DB_IMAGE:-memql-db:16-dev}"
readonly BASE="${LIVE_PORT_BASE:-18460}"   # twelve local ports from here, and from 1540 above a hundred for each instance of the answers
readonly ORIGIN="https://identity.test"
readonly INIT='set -eu
printf "%s\n" memql_dev > /tmp/pw
initdb -D /tmp/data -U memql --pwfile=/tmp/pw --auth-local=trust --auth-host=scram-sha-256 \
    --encoding=UTF8 --locale=C \
    -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c max_connections=400 \
    -c shared_preload_libraries=timescaledb -c timescaledb.telemetry_level=off \
    -c "listen_addresses=*" >/tmp/initdb.log
echo "host all all all scram-sha-256" >> /tmp/data/pg_hba.conf
echo "CREATE DATABASE memql;" | postgres --single -D /tmp/data postgres >/dev/null
exec postgres -D /tmp/data'

work=""; db=""; pids=()

function fail() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

function cleanup() {
    stop_nodes
    [[ -n "$db" ]] && docker rm -f "$db" "$db-answers" >/dev/null 2>&1 || true
    if [[ -n "$work" && -z "${LIVE_KEEP_LOGS:-}" ]]; then rm -r "$work"; else printf 'Logs kept in %s\n' "$work" >&2; fi
}

function start_database() {
    docker image inspect "$IMAGE" >/dev/null 2>&1 \
        || fail "the database image ${IMAGE} is not on this machine: build it in the engine with 'make db-image', or name an empty database in MEMQL_DATABASE_DSN"
    db="os-live-db-$$"
    docker run -d --rm --name "$db" -p 127.0.0.1::5432 --entrypoint bash "$IMAGE" -c "$INIT" >/dev/null \
        || fail "could not start a database from ${IMAGE}"
    local i port
    for i in $(seq 1 60); do
        if docker exec "$db" pg_isready -q -h 127.0.0.1 -p 5432 -U memql -d memql; then
            port="$(docker port "$db" 5432/tcp | head -n 1)"
            export MEMQL_DATABASE_DSN="postgres://memql:memql_dev@127.0.0.1:${port##*:}/memql?sslmode=disable"
            return 0
        fi
        sleep 1
    done
    fail "the database from ${IMAGE} did not start within 60 seconds"
}

# start_node <binary> <node type> <first of its three ports>
function start_node() {
    local binary=$1 type=$2 port=$3 i pid
    MEMQL_NODE_TYPE="$type" MEMQL_NODE_ID="live-$type" \
    MEMQL_SERVER_ADDRESS="127.0.0.1:$port" MEMQL_GRPC_ADDRESS="127.0.0.1:$((port + 1))" \
    MEMQL_NODE_SERVICE_ADDRESS="127.0.0.1:$((port + 2))" \
        "bin/$binary" > "$work/$type.log" 2>&1 &
    pid=$!; pids+=("$pid")
    for i in $(seq 1 120); do
        [[ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/readyz" || true)" == 200 ]] && return 0
        kill -0 "$pid" 2>/dev/null || break
        sleep 1
    done
    tail -n 40 "$work/$type.log" >&2
    fail "the $type node did not answer 200 at /readyz"
}

# start_nodes starts the script's own nodes on the database that MEMQL_DATABASE_DSN names.
function start_nodes() {
    # The page people use, at os.<domain>, calls the sign-in node from its own
    # address.
    MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS="https://os.test" start_node os-identity identity "$BASE"
    export MEMQL_IDENTITY_VERIFIER_BASE_URL="http://127.0.0.1:$BASE"
    export MEMQL_IDENTITY_VERIFIER_EXPECTED_ISSUER="$ORIGIN" MEMQL_IDENTITY_VERIFIER_AUDIENCE=memql
    # Fleet is on for these two alone: a test that starts nodes of its own says
    # so for each.
    MEMQL_FLEET=on start_node os-bff bff "$((BASE + 3))"
    start_workbench_live
    MEMQL_FLEET=on MEMQL_PARENT_ADDRESS="127.0.0.1:$((BASE + 5))" start_node os-node sites "$((BASE + 9))"
    export LIVE_SITES_HTTP="127.0.0.1:$((BASE + 9))"
}

# The tests on the script's own nodes about what only an instance has where roles decide: groups,
# grants, titles and client accounts. They have nodes with MEMQL_PLACES=off, on a database beside
# the first. A test with nodes of its own says there how they decide.
readonly BY_ROLE='TestPeopleLive|TestMemberAndViewerLive|TestCampaignRightsLive|TestAssistantDoorLive|TestAssistantActionLive|TestFleetCockpitLive|TestFleetAndPeopleLive|TestSiteSettingsCasesLive'

# in_database <statement> has the database run it, with its own program where it is ours.
function in_database() {
    if [[ -n "$db" ]]; then docker exec "$db" psql -q -U memql -d memql -c "$1"; else psql -q "$MEMQL_DATABASE_DSN" -c "$1"; fi
}

function stop_nodes() {
    local pid
    for pid in "${pids[@]:-}"; do [[ -n "$pid" ]] && kill "$pid" 2>/dev/null || true; done
    for pid in "${pids[@]:-}"; do [[ -n "$pid" ]] && wait "$pid" 2>/dev/null || true; done
    pids=()
}

# What everybody gets (tests/live/answers_live_test.go) is asked of some forty instances, each with
# a database of its own. On a Mac every question to a database goes through Docker's own port,
# which takes most of the time, so there the test runs in Linux, beside the database.
# test_answers_live <test>
function test_answers_live() {
    local test=$1
    [[ -z "${ANSWERS_RAW:-}" ]] || ANSWERS_RAW="$(cd "$ANSWERS_RAW" && pwd -P)" # the test runs in another folder
    if [[ -z "$db" || "$(uname -s)" != Darwin ]]; then
        "${GO:-go}" test -tags live -count=1 -timeout 60m -v -run "^$test\$" ./tests/live
        return
    fi
    local name names=()
    for name in $(compgen -e | grep -E '^(MEMQL|ANSWERS|LIVE)_'); do names+=(--env "$name"); done
    [[ -z "${ANSWERS_RAW:-}" ]] || names+=(--volume "$ANSWERS_RAW:$ANSWERS_RAW")
    CGO_ENABLED=0 GOOS=linux "${GO:-go}" test -tags live -c -o "$work/answers.test" ./tests/live || return
    docker run --rm --name "$db-answers" --network "container:$db" "${names[@]}" \
        --env MEMQL_DATABASE_DSN="postgres://memql:memql_dev@127.0.0.1:5432/memql?sslmode=disable" \
        --volume "$PWD:$PWD" --volume "$work:$work" --workdir "$PWD/tests/live" --entrypoint "$work/answers.test" "$IMAGE" \
        -test.run "^$test\$" -test.timeout 60m -test.v
}

function main() {
    work="$(mktemp -d)"
    trap cleanup EXIT
    [[ -n "${MEMQL_DATABASE_DSN:-}" ]] || start_database
    # A database that does not answer fails the test that needs it. Without this
    # the test is skipped, and the run passes.
    export MEMQL_REQUIRE_DB=1

    export MEMQL_DOMAIN=example.test
    export MEMQL_FILE_STORAGE_DIR="$work/files"
    mkdir -p "$MEMQL_FILE_STORAGE_DIR"
    export MEMQL_MASTER_KEY="$(openssl rand -hex 32)"
    configure_workbench_live
    export MEMQL_SERVICE_NAME=memql MEMQL_DEPLOY_PROVIDER=docker-local
    export MEMQL_IDENTITY_ENABLED=true MEMQL_IDENTITY_BASE_URL="$ORIGIN"
    export MEMQL_IDENTITY_BRAND_NAME="Example Organization" MEMQL_IDENTITY_BOOTSTRAP_DOMAIN=test
    export MEMQL_IDENTITY_REGISTERED_CLIENTS='[{"clientId":"example-client","redirectURIs":["http://127.0.0.1:7421/callback"]}]'
    export MEMQL_ASSISTANT_CLIENTS='[{"clientId":"https://assistant.example/client.json","redirectURIs":["https://assistant.example/callback"],"name":"Helper","assistant":"helper"}]'
    # The door for assistants, which the sign-in node and the API node both read.
    # So does every node a test starts: this and the clients above are exported,
    # and the test program holds the door as the nodes' own programs do.
    export MEMQL_ASSISTANT_DOOR_URL="http://127.0.0.1:$((BASE + 3))/mcp"
    MEMQL_IDENTITY_SIGNING_KEY_B64="$(head -c 32 /dev/urandom | base64)"
    export MEMQL_IDENTITY_SIGNING_KEY_B64

    # The file of answers is written anew, by a test that asks none of the nodes here.
    # The one of the older roles (MEMQL_PLACES=off) is compared, unless ANSWERS_WRITE says to write it.
    if [[ "${1:-}" == answers ]]; then
        [[ "${MEMQL_PLACES:-}" == off ]] || export ANSWERS_WRITE=1
        export MEMQL_IDENTITY_VERIFIER_EXPECTED_ISSUER="$ORIGIN" MEMQL_IDENTITY_VERIFIER_AUDIENCE=memql
        test_answers_live TestAnswersLive
        return
    fi

    start_nodes
    printf 'Sign-in, API, workbench and sites nodes answer 200 at /readyz\n' >&2

    # LIVE_RUN, when set, is the whole pattern of the tests run here, and the
    # build worker's test is left out.
    local pattern="${LIVE_RUN:-^(TestFleetLive|TestFleetMachineLive|TestFleetCockpitLive|TestFleetWorkstationPasskeyLive|TestFleetCockpitNotSwitchedOnLive|TestFleetDatabaseLive|TestWorkstationIdentitiesLive|TestWorkstationInstancesLive|TestWorkstationCounterLive|TestWorkstationAdapterLive|TestWorkstationProfilesLive|TestWorkstationImageLive|TestWorkstationApprovalLive|TestWorkstationClientLive|TestWorkstationRebuildLive|TestWorkstationPauseLockLive|TestWorkstationMissedStartLive|TestWorkstationResumeEnrollmentLive|TestWorkstationHandoffRaceLive|TestFleetErasesSomebodyLive|TestTheDatabaseStoodStillLive|TestFleetManyWaitingLive|TestFleetAccountsWaitApartLive|TestFleetLooksAtWhatIsOpenLive|TestDiscoveryActionsLive|TestDiscoverySwitchLive|TestAppDiscoveryLive|TestIdentityStepsLive|TestDiscoveryFailedReadLive|TestReviewedFormsLive|TestCommerceLive|TestRequestHealthLive|TestRequestHealthCutoverLive|TestAudienceLive|TestAudienceOverviewLive|TestHistoryLive|TestSiteSettingsCasesLive|TestSourceDeliveryLive|TestSourcePolicyConcurrentEditLive|TestGeneratedSourceLive|TestHostedQueueLive|TestHostedFailedStepLive|TestHostedNotificationsLive|TestPackagePublicationLive|TestDeployCommandLive|TestDeploymentRunsLive|TestAbandonedRunsLive|TestOwnerToolLive|TestCustomDomainLive|TestShopperFormsLive|TestBrowserEmailLive|TestEmailSendingLive|TestWholesaleIntakeLive|TestWholesaleNoticeLive|TestSiteAccessLive|TestReviewManagementLive|TestInterfaceStoreLive|TestInterfaceShellLive|TestStandInAgreesWithTheSignInNode|TestAReceiptLockTakesATransactionOfItsOwn|TestCampaignsLive|TestCampaignRightsLive|TestWhoGetsThemLive|TestNewsletterSignupLive|TestJourneysLive|TestAppsEndAndComeBackLive|TestTheOwnersFileLive|TestEmailPagesLive|TestMovePeopleLive|TestEmailLive|TestEmailFeedbackLive|TestOwnerRolesLive|TestLostPasskeyLive|TestWorkLive|TestAssistantDoorLive|TestAssistantActionLive|TestAssistantApprovalLive|TestPeopleLive|TestFleetAndPeopleLive|TestMemberAndViewerLive|TestFleetWaitsForTheLetterLive|TestAWebsiteWaitsForTheLetterLive|TestAWebsiteWorksWithoutItsPersonLive|TestARepositoryOutlivesItsPersonLive|TestPeopleCommandLive|TestTeamRolesLive|TestTeamPagesLive|TestTheTeamThroughAnAgentProviderLive|TestPeopleComeAndGoLive|TestEveryTableSaysWhatBecomesOfItLive|TestNewslettersLive|TestEveryUseHasItsPermission|TestWhatGoesOnAfterItsAnswerIsNamed|TestATickIsEnoughLive|TestATickIsEnoughForEachStepLive|TestEachKindIsReadByItsPermissionLive|TestAManagerSetsMailUpLive|TestAnswersLive|TestAnswersWithoutAppsLive)$}"
    [[ -n "${LIVE_RUN:-}" ]] || test_workbench_live
    export LIVE_SIGNIN_HTTP="127.0.0.1:$BASE" LIVE_API_HTTP="127.0.0.1:$((BASE + 3))" LIVE_API_STREAM="127.0.0.1:$((BASE + 4))"
    export LIVE_SIGNIN_LOG="$work/identity.log" LIVE_API_LOG="$work/bff.log"
    export LIVE_WORKBENCH_LOG="$work/workbench.log" LIVE_SITES_LOG="$work/sites.log"
    # One package after the other: the stand-in's test asks the sign-in node
    # the tests in tests/live claim. Those wait for the nodes' own schedules, and
    # together they take 20 to 40 minutes, the longer the busier the machine is.
    # Go gives a package ten.
    local status=0
    "${GO:-go}" test -tags live -count=1 -timeout 60m -v -skip "^(TestAnswersLive|TestAnswersWithoutAppsLive|TestATickIsEnoughLive|$BY_ROLE)\$" -run "$pattern" ./tests/live || status=$?
    # This one changes one website more than thirty times a minute. The automation
    # that follows would be stopped as one that goes in circles, and a program
    # reads that limit when it starts.
    if "${GO:-go}" test -tags live -list "$pattern" ./tests/live | grep -cx TestATickIsEnoughLive >/dev/null; then
        MEMQL_MAX_AUTOMATION_EXECUTIONS_PER_ROW=1000 "${GO:-go}" test -tags live -count=1 -timeout 20m -v -run '^TestATickIsEnoughLive$' ./tests/live || status=$?
    fi
    local answers
    for answers in TestAnswersLive TestAnswersWithoutAppsLive; do
        if "${GO:-go}" test -tags live -list "$pattern" ./tests/live | grep -cx "$answers" >/dev/null; then test_answers_live "$answers" || status=$?; fi
    done
    "${GO:-go}" test -tags live -count=1 -v -run "$pattern" ./fleet || status=$?
    "${GO:-go}" test -tags live -count=1 -v -run "$pattern" ./interface/standin || status=$?
    "${GO:-go}" test -tags live -count=1 -v -run "$pattern" ./email || status=$?
    local by_role
    by_role="$("${GO:-go}" test -tags live -list "$pattern" ./tests/live | grep -Ex "$BY_ROLE" | paste -sd '|' -)" || true
    if [[ -n "$by_role" ]]; then
        stop_nodes
        in_database 'CREATE DATABASE by_role'
        MEMQL_DATABASE_DSN="$(sed -E 's#(//[^/]*/)[^?]*#\1by_role#' <<<"$MEMQL_DATABASE_DSN")"
        export MEMQL_PLACES=off MEMQL_DATABASE_DSN
        start_nodes
        "${GO:-go}" test -tags live -count=1 -timeout 30m -v -run "^($by_role)\$" ./tests/live || status=$?
    fi
    return "$status"
}

source scripts/workbench-live.sh
main "$@"
