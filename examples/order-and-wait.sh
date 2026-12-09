#!/bin/sh
# Order one LXC container for a client, wait until it is ready, then print
# the command to log in. Safe to run again after a crash: pass the same
# ORDER_KEY and the order is placed (and charged) once.
#
#   ORDER_KEY=acme-web-01-2026-12 ./order-and-wait.sh
set -eu

PLAN=${PLAN:-lxc-micro}
OS=${OS:-ubuntu-24.04}
HOSTNAME=${HOSTNAME_WANTED:-acme-web-01}
LABEL=${LABEL:-ACME Ltd}
ORDER_KEY=${ORDER_KEY:-$(uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid)}

# The price, without ordering anything.
velordp orders create --plan "$PLAN" --os "$OS" --hostname "$HOSTNAME" --label "$LABEL" --dry-run

# Place it (no prompt in a script, so --yes) and wait for the server.
velordp orders create --plan "$PLAN" --os "$OS" --hostname "$HOSTNAME" --label "$LABEL" \
  --idempotency-key "$ORDER_KEY" --yes --wait --json >order.json

jq -r '.order.servers[] | "\(.name)  \(.ip)  ssh port \(.port // 22)"' order.json
velordp ssh --print "$HOSTNAME"
