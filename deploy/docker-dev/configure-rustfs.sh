#!/usr/bin/env bash
set -euo pipefail
set +x
cd "$(dirname "$0")"

[ -f .env ] && set -a && . ./.env && set +a

: "${MAA_RUSTFS_ENDPOINT:?请在 .env 设置 MAA_RUSTFS_ENDPOINT（S3 API 地址，不含 http://）}"
: "${MAA_RUSTFS_ACCESS_KEY:?请在 .env 设置 MAA_RUSTFS_ACCESS_KEY}"
: "${MAA_RUSTFS_SECRET_KEY:?请在 .env 设置 MAA_RUSTFS_SECRET_KEY}"

export MAA_RUSTFS_BUCKET="${MAA_RUSTFS_BUCKET:-maa-assets}"
export MAA_RUSTFS_BASE_PATH="${MAA_RUSTFS_BASE_PATH:-assets}"
export MAA_RUSTFS_USE_SSL="${MAA_RUSTFS_USE_SSL:-false}"

python3 - <<'PY'
import json
import os
import re
import tempfile
from pathlib import Path

endpoint = os.environ["MAA_RUSTFS_ENDPOINT"].strip()
for prefix in ("http://", "https://"):
    if endpoint.startswith(prefix):
        endpoint = endpoint[len(prefix):]
endpoint = endpoint.rstrip("/")
access_key = os.environ["MAA_RUSTFS_ACCESS_KEY"]
secret_key = os.environ["MAA_RUSTFS_SECRET_KEY"]
bucket = os.environ["MAA_RUSTFS_BUCKET"]
base_path = os.environ["MAA_RUSTFS_BASE_PATH"].strip("/")
use_ssl = os.environ["MAA_RUSTFS_USE_SSL"].lower() in {"1", "true", "yes", "on"}
redis_addr = os.environ.get("MAA_REDIS_ADDR", "127.0.0.1:6379").strip()
redis_password = os.environ.get("MAA_REDIS_PASSWORD", "")
redis_db = int(os.environ.get("MAA_REDIS_DB", "0"))
use_redis = os.environ.get("MAA_USE_REDIS", "true").lower() in {"1", "true", "yes", "on"}
scheme = "https" if use_ssl else "http"

def q(value):
    return json.dumps(value, ensure_ascii=False)

block = f'''minio:
    endpoint: {q(endpoint)}
    access-key-id: {q(access_key)}
    access-key-secret: {q(secret_key)}
    bucket-name: {q(bucket)}
    use-ssl: {str(use_ssl).lower()}
    base-path: {q(base_path)}
    bucket-url: {q(f"{scheme}://{endpoint}/{bucket}")}
'''

redis_block = f'''redis:
    useCluster: false
    addr: {q(redis_addr)}
    password: {q(redis_password)}
    db: {redis_db}
    clusterAddrs:
        - {q(redis_addr)}
'''

redis_list_block = f'''redis-list:
    - name: cache
      useCluster: false
      addr: {q(redis_addr)}
      password: {q(redis_password)}
      db: {redis_db}
      clusterAddrs:
          - {q(redis_addr)}
'''

def block_span(text, name):
    # Viper may reorder top-level keys and emit an unindented YAML list.
    keys = list(re.finditer(r"(?m)^([\w-]+):[^\n]*$", text))
    for index, key in enumerate(keys):
        if key.group(1) == name:
            end = keys[index + 1].start() if index + 1 < len(keys) else len(text)
            return key.start(), end
    raise SystemExit(f"配置中缺少 {name} 节")

def replace_block(text, name, block):
    start, end = block_span(text, name)
    return text[:start] + block + text[end:]

runtime = Path("config.yaml")
if runtime.is_symlink():
    raise SystemExit("config.yaml 必须是普通文件，不覆盖链接")
source = runtime if runtime.exists() else Path("config.init.yaml")
text = source.read_text(encoding="utf-8")
text = replace_block(text, "minio", block)
text = replace_block(text, "redis", redis_block)
text = replace_block(text, "redis-list", redis_list_block)
start, end = block_span(text, "system")
system = text[start:end]
for name, value in (("use-redis", str(use_redis).lower()), ("oss-type", "minio")):
    system, count = re.subn(rf"(?m)^([ \t]+{name}:[ \t]*).*$", lambda m: m[1] + value, system, count=1)
    if count != 1:
        raise SystemExit(f"配置中缺少 system.{name}")
text = text[:start] + system + text[end:]

fd, temp_name = tempfile.mkstemp(prefix=".config.yaml.", dir=runtime.parent)
temp = Path(temp_name)
try:
    with os.fdopen(fd, "w", encoding="utf-8") as file:
        file.write(text)
    temp.replace(runtime)
finally:
    temp.unlink(missing_ok=True)
PY

echo "Redis 与 RustFS/MinIO 配置已写入运行文件 config.yaml；初始化模板未改动"
