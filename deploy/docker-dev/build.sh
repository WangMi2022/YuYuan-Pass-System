#!/usr/bin/env bash
set -euo pipefail
export DOCKER_BUILDKIT=0
export COMPOSE_DOCKER_CLI_BUILD=0
cd "$(dirname "$0")"
compose_dir=$PWD
# Keep the active project's bind mounts when publishing source to a separate tree.
project_dir="${MAA_RUNTIME_PROJECT_DIR:-$compose_dir}"
if [ ! -f "$project_dir/.env" ]; then
  echo "缺少 Compose 项目的 .env，请先配置部署环境" >&2
  exit 1
fi
case "${MAA_IMAGE_REVISION:-unknown}" in
  unknown) ;;
  *) [[ "$MAA_IMAGE_REVISION" =~ ^[0-9a-f]{40}$ ]] || { echo "镜像修订号必须为完整 Git 提交哈希" >&2; exit 2; } ;;
esac
if docker image inspect registry.cn-zhangjiakou.aliyuncs.com/yunli_mid_platform/nginx:alpine >/dev/null 2>&1; then
  docker tag registry.cn-zhangjiakou.aliyuncs.com/yunli_mid_platform/nginx:alpine nginx:alpine >/dev/null
fi
docker compose --project-directory "$project_dir" --env-file "$project_dir/.env" -f "$compose_dir/docker-compose.yml" build "$@"
