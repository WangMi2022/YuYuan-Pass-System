#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work:?}"' EXIT
cp "$script_dir/configure-rustfs.sh" "$work/"
cat > "$work/config.init.yaml" <<'YAML'
minio:
    access-key-id: ""
    access-key-secret: ""
redis:
    password: ""
redis-list: []
system:
    use-redis: false
    oss-type: local
mongo: {}
YAML
cp "$work/config.init.yaml" "$work/template-before"
export MAA_RUSTFS_ENDPOINT='https://example.invalid:9000/'
export MAA_RUSTFS_ACCESS_KEY='fixture-access'
export MAA_RUSTFS_SECRET_KEY='fixture-\g<1>-secret'
export MAA_REDIS_PASSWORD='fixture-redis'
export MAA_REDIS_ADDR='redis.fixture:6379'

# A fresh runtime file should be created with restricted permissions, even if
# the templates' YAML keys were serialized in a different order.
bash "$work/configure-rustfs.sh"
cmp -s "$work/config.init.yaml" "$work/template-before"
test "$(stat -c '%a' "$work/config.yaml")" = 600
grep -Fq 'endpoint: "example.invalid:9000"' "$work/config.yaml"
grep -Fq 'access-key-secret: "fixture-\\g<1>-secret"' "$work/config.yaml"
grep -Fq 'password: "fixture-redis"' "$work/config.yaml"
grep -Fq 'oss-type: minio' "$work/config.yaml"

printf '\ncustom: "keep-me"\n' >> "$work/config.yaml"
MAA_RUSTFS_BUCKET=second-pass bash "$work/configure-rustfs.sh"
grep -Fq 'bucket-name: "second-pass"' "$work/config.yaml"
grep -Fq 'custom: "keep-me"' "$work/config.yaml"
cmp -s "$work/config.init.yaml" "$work/template-before"

if grep -Eq '^[[:space:]]*COPY .*(config\.init\.yaml|config\.yaml)' "$script_dir/server.Dockerfile"; then
  printf 'Runtime configuration must not be copied to the server image.\n' >&2
  exit 1
fi
printf 'Runtime config isolation: PASS\n'
