#!/usr/bin/env bash
# Ferron access log watchdog (ferronweb/ferron#1034: in 3.0.0-rc.11 the
# access log can stop writing while the proxy keeps serving).
# Sends one request through Ferron, waits, and checks that access.log grew.
# If it did not and the log is also stale, it runs the recovery action and
# checks again. Logs one journal line either way. Never touches cloudflared.
# Install (Nate, on prod):
#   sudo install -m 755 deploy/ferron-log-watchdog.sh /usr/local/bin/
#   sudo install -m 644 deploy/ferron-log-watchdog.{service,timer} /etc/systemd/system/
#   sudo systemctl daemon-reload && sudo systemctl enable --now ferron-log-watchdog.timer
#   journalctl -u ferron-log-watchdog  # one line per recovery
set -uo pipefail

LOG=${FERRON_ACCESS_LOG:-/var/log/ferron/access.log}
HOST=${FERRON_HOST:-evesynapse.app}
STALE_SECS=${FERRON_STALE_SECS:-600}
ACTION=${FERRON_RECOVER:-reload}   # reload or restart
WAIT=${FERRON_WAIT_SECS:-5}
UNIT=${FERRON_UNIT:-ferron.service}

size() { stat -c %s "$LOG" 2>/dev/null || echo 0; }
age() { echo $(( $(date +%s) - $(stat -c %Y "$LOG" 2>/dev/null || echo 0) )); }
probe() {
	# Origin pulls use mTLS, so the handshake may be refused; the stale check covers that.
	curl -sk -o /dev/null --max-time 5 --resolve "$HOST:443:127.0.0.1" "https://$HOST/healthz" || true
}
grew() {
	local before; before=$(size)
	probe
	sleep "$WAIT"
	[ "$(size)" != "$before" ]
}

if grew || [ "$(age)" -lt "$STALE_SECS" ]; then
	exit 0
fi

stale=$(age)
before=$(size)
systemctl "$ACTION" "$UNIT"
sleep "$WAIT"
probe
sleep "$WAIT"
if [ "$(size)" != "$before" ]; then
	echo "ferron access log was frozen for ${stale}s; $ACTION recovered it"
else
	echo "ferron access log was frozen for ${stale}s; $ACTION did not recover it" >&2
	exit 1
fi
