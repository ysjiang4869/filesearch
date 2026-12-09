#!/bin/sh
# 按既定策略为 NAS 10 个可搜索共享目录构建/增量更新 sist2 索引，并重建 search.sist2。
#
# 默认分策略（无参数执行时运行全部 10 个目录）：
#   - 全文索引（无缩略图、跳过压缩包、不开重型 OCR）：Documents Library homes Family PC Public（排除 /Public/container）
#   - 文件名快索引（--fast）：Photos Media Download Multimedia
#
# 用法示例：
#   ./index-shares.sh                        # 按默认分策略增量更新全部 10 个共享目录
#   ./index-shares.sh Documents Library        # 仅增量更新指定目录（自动沿用其默认策略）
#   ./index-shares.sh --fast Documents         # 强制以 --fast 模式扫描指定目录
#   ./index-shares.sh --ocr Documents          # 强制以图片 OCR 模式扫描指定目录
set -eu

export DOCKER_CONFIG=/share/homes/nasuser/.docker
DOCKER=/share/CACHEDEV1_DATA/.qpkg/container-station/bin/docker
IMAGE="${FILESEARCH_IMAGE:-filesearch:1.1.1}"
BASE=/share/Public/container/filesearch

ALL_SHARES="Documents Library homes Family PC Public Photos Media Download Multimedia"

MODE_OVERRIDE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --fast) MODE_OVERRIDE="fast"; shift ;;
    --full) MODE_OVERRIDE="full"; shift ;;
    --ocr)  MODE_OVERRIDE="ocr"; shift ;;
    --all)  shift ;;
    --)     shift; break ;;
    -*)     echo "未知选项: $1" >&2; exit 2 ;;
    *)      break ;;
  esac
done

if [ $# -eq 0 ]; then
  set -- $ALL_SHARES
fi

# 通用排除：回收站、缩略图、同步缓存、版本库、依赖缓存与 sist2 自身索引目录
BASE_EXCLUDE='/(?:@Recycle|\.@__thumb|\.@__desc|\.@upload_cache|\.streams|\.qsync|\.qsync_sn|\.syncing_db|\.git|node_modules|\.DS_Store|\.AppleDouble|TheVolumeSettingsFolder|@Recently-Snapshot|@DownloadStationTempFiles)(?:/|$)'

default_mode_for() {
  case "$1" in
    Photos|Media|Download|Multimedia) echo "fast" ;;
    *) echo "full" ;;
  esac
}

display_name_for() {
  case "$1" in
    Public) echo "Public（全文，不含 container）" ;;
    Photos|Media|Download|Multimedia) echo "$1（文件名）" ;;
    *) echo "$1（全文）" ;;
  esac
}

exclude_for() {
  case "$1" in
    Public) printf '%s|^/nas/Public/container(?:/|$)' "$BASE_EXCLUDE" ;;
    *)      printf '%s' "$BASE_EXCLUDE" ;;
  esac
}

for share in "$@"; do
  if [ ! -d "/share/$share" ]; then
    echo "跳过不存在的共享目录: /share/$share" >&2
    continue
  fi
  mode="${MODE_OVERRIDE:-$(default_mode_for "$share")}"
  out_name="$(printf '%s' "$share" | tr '[:upper:]' '[:lower:]')"
  label="$(display_name_for "$share")"
  excl="$(exclude_for "$share")"

  echo "==> [$(date '+%H:%M:%S')] 扫描 /share/$share -> /index/${out_name}.sist2 (mode=$mode)"
  case "$mode" in
    fast)
      "$DOCKER" run --rm --cpus 1 --memory 384m --entrypoint /tools/sist2 \
        -v "$BASE/sist2-4.2.3:/tools/sist2:ro" \
        -v "$BASE/sist2:/index" \
        -v "/share/$share:/nas/$share:ro" \
        "$IMAGE" scan \
        --threads 1 --fast --no-stats --incremental \
        --exclude "$excl" \
        --name "$label" \
        --output "/index/${out_name}.sist2" \
        "/nas/$share"
      ;;
    ocr)
      "$DOCKER" run --rm --cpus 1 --memory 512m --entrypoint /tools/sist2 \
        -e TESSDATA_PREFIX=/usr/share/tesseract-ocr/5/tessdata \
        -e OMP_THREAD_LIMIT=1 \
        -v "$BASE/sist2-4.2.3:/tools/sist2:ro" \
        -v "$BASE/sist2:/index" \
        -v "/share/$share:/nas/$share:ro" \
        "$IMAGE" scan \
        --threads 1 --thumbnail-count 1 --thumbnail-size 256 --thumbnail-quality 30 \
        --content-size 524288 --archive skip --no-stats --job-timeout 30 \
        --ocr-lang chi_sim+eng --ocr-images --incremental \
        --exclude "$excl" \
        --name "$label" \
        --output "/index/${out_name}.sist2" \
        "/nas/$share"
      ;;
    *)
      "$DOCKER" run --rm --cpus 1 --memory 512m --entrypoint /tools/sist2 \
        -v "$BASE/sist2-4.2.3:/tools/sist2:ro" \
        -v "$BASE/sist2:/index" \
        -v "/share/$share:/nas/$share:ro" \
        "$IMAGE" scan \
        --threads 1 --thumbnail-count 0 \
        --content-size 524288 --archive skip --no-stats --job-timeout 30 --incremental \
        --exclude "$excl" \
        --name "$label" \
        --output "/index/${out_name}.sist2" \
        "/nas/$share"
      ;;
  esac
done

# 将已存在的业务 .sist2 逐个写入统一的 search.sist2（sist2 sqlite-index 每次仅接受单个索引参数）
FOUND_ANY=0
for share in $ALL_SHARES; do
  bn="$(printf '%s' "$share" | tr '[:upper:]' '[:lower:]').sist2"
  if [ -f "$BASE/sist2/$bn" ]; then
    FOUND_ANY=1
    break
  fi
done

if [ "$FOUND_ANY" -eq 1 ]; then
  echo "==> [$(date '+%H:%M:%S')] 重建 /index/search.sist2（逐个写入全部业务索引）"
  rm -f "$BASE/sist2/search.sist2.tmp" "$BASE/sist2/search.sist2.tmp-wal" "$BASE/sist2/search.sist2.tmp-shm"
  for share in $ALL_SHARES; do
    bn="$(printf '%s' "$share" | tr '[:upper:]' '[:lower:]').sist2"
    [ -f "$BASE/sist2/$bn" ] || continue
    echo "    -> sqlite-index /index/$bn"
    "$DOCKER" run --rm --cpus 1 --memory 512m --entrypoint /tools/sist2 \
      -v "$BASE/sist2-4.2.3:/tools/sist2:ro" \
      -v "$BASE/sist2:/index" \
      "$IMAGE" sqlite-index --search-index /index/search.sist2.tmp "/index/$bn"
  done
  mv -f "$BASE/sist2/search.sist2.tmp" "$BASE/sist2/search.sist2"
  echo "==> [$(date '+%H:%M:%S')] 重启 filesearch-sist2 加载最新索引"
  "$DOCKER" restart filesearch-sist2 >/dev/null 2>&1 || true
fi
