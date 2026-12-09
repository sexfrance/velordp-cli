#!/bin/sh
# Renew every active server whose paid period ends within DAYS days, one
# month at a time, paid from the balance. Prints the price of each first;
# set CONFIRM=1 to actually pay.
set -eu

DAYS=${DAYS:-7}
LIMIT=$(date -u -d "+$DAYS days" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -v+"$DAYS"d +%Y-%m-%dT%H:%M:%SZ)

velordp servers list --status active --json |
  jq -r --arg limit "$LIMIT" '.servers[] | select(.expiresAt != null and .expiresAt < $limit) | .id' |
  while read -r id; do
    if [ "${CONFIRM:-0}" = "1" ]; then
      velordp servers extend "$id" --months 1 --yes
    else
      velordp servers extend "$id" --months 1 --dry-run
    fi
  done
