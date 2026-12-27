#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=_common.sh
source "${SCRIPT_DIR}/_common.sh"

ACTION="${1:-}"
shift || true

load_tf_outputs

case "$ACTION" in
  ssh)
    vm_ssh_interactive
    ;;
  ps|status)
    vm_ssh "${REMOTE_COMPOSE} ps && echo '' && df -h / /var/lib/splitledger && echo '' && free -h"
    ;;
  logs)
    SERVICE="${1:-}"
    TAIL="${2:-50}"
    validate_service "$SERVICE"
    validate_tail "$TAIL"
    if [[ -n "$SERVICE" ]]; then
      vm_ssh "${REMOTE_COMPOSE} logs --tail=${TAIL} ${SERVICE}"
    else
      vm_ssh "${REMOTE_COMPOSE} logs --tail=${TAIL}"
    fi
    ;;
  cloud-logs)
    SERVICE="${1:-}"
    TAIL="${2:-50}"
    FRESHNESS="${3:-24h}"
    validate_service "$SERVICE"
    validate_tail "$TAIL"
    validate_freshness "$FRESHNESS"
    FILTER="logName=\"projects/${TF_PROJECT_ID}/logs/gcplogs-docker-driver\" AND jsonPayload.instance.name=\"${TF_INSTANCE_NAME}\""
    if [[ -n "$SERVICE" ]]; then
      FILTER="${FILTER} AND (jsonPayload.container.name=\"/${SERVICE}\" OR jsonPayload.container.name=\"${SERVICE}\")"
    fi
    gcloud logging read "$FILTER" \
      --project="$TF_PROJECT_ID" \
      --limit="$TAIL" \
      --freshness="$FRESHNESS" \
      --order=desc \
      --format='value[separator=" "](timestamp,jsonPayload.container.name,jsonPayload.message)' \
      | awk '
          n == 0 || /^[0-9]{4}-[0-9]{2}-[0-9]{2}T/ { n++; entries[n] = $0; next }
          { entries[n] = entries[n] "\n" $0 }
          END { for (i = n; i >= 1; i--) print entries[i] }
        '
    ;;
  restart)
    SERVICE="${1:-splitledger}"
    validate_service "$SERVICE"
    vm_ssh "${REMOTE_COMPOSE} restart ${SERVICE} && ${REMOTE_COMPOSE} ps"
    ;;
  *)
    echo "Usage: $0 <ssh|ps|logs [service] [tail]|cloud-logs [service] [tail] [freshness]|restart [service]>" >&2
    exit 1
    ;;
esac
