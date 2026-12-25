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
  restart)
    SERVICE="${1:-splitledger}"
    validate_service "$SERVICE"
    vm_ssh "${REMOTE_COMPOSE} restart ${SERVICE} && ${REMOTE_COMPOSE} ps"
    ;;
  *)
    echo "Usage: $0 <ssh|ps|logs [service] [tail]|restart [service]>" >&2
    exit 1
    ;;
esac
