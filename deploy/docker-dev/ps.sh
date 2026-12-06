#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
project_dir="${MAA_RUNTIME_PROJECT_DIR:-$PWD}"
docker compose --project-directory "$project_dir" --env-file "$project_dir/.env" -f "$PWD/docker-compose.yml" ps
