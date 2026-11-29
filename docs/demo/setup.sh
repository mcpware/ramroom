# Sourced (hidden) at the start of docs/demo/demo.tape. Simulated machine:
# RAMROOM_TEST_AVAILABLE_MB fixes free RAM at 13 GB so the queue is reproducible;
# the README says the GIF is a simulation. State and config live in a temp dir.
# Usage: RAMROOM_BIN=/path/to/ramroom vhs docs/demo/demo.tape   (from the repo root)
D=$(mktemp -d /tmp/rr-demo.XXXX)
mkdir -p "$D/bin" && cp "${RAMROOM_BIN:?build ramroom first}" "$D/bin/ramroom"
printf 'floor_mb = 4096.0\nhard_mb = 2048.0\nreap_idle_claude_sessions = false\n' > "$D/config.toml"
export PATH="$D/bin:$PATH" RAMROOM_STATE_DIR="$D/state" RAMROOM_CONFIG="$D/config.toml" \
  RAMROOM_TEST_AVAILABLE_MB=13000 RAMROOM_TEST_PRESSURE=0 CLAUDE_CODE_SESSION_ID= PS1='$ '
cd "$(dirname "${BASH_SOURCE[0]}")"
ramroom daemon >"$D/daemon.out" 2>&1 &
sleep 2
# teach ramroom how long a backtest takes, then start one as "another session"
RAMROOM_TEST_OWNER=research-session ramroom run --mem 7G --label backtest -- python3 backtest.py 20 >/dev/null 2>&1
RAMROOM_TEST_OWNER=research-session ramroom run --detach --mem 7G --label backtest -- python3 backtest.py 20 >/dev/null 2>&1
sleep 1
