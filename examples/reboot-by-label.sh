#!/bin/sh
# Reboot every active server of one client, one after the other.
#   ./reboot-by-label.sh "ACME Ltd"
set -eu

LABEL=${1:?give the client label, for example: ./reboot-by-label.sh "ACME Ltd"}

velordp servers list --status active --label "$LABEL" --json |
  jq -r '.servers[].id' |
  while read -r id; do
    velordp servers reboot "$id"
  done
