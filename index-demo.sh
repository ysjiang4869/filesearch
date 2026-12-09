#!/bin/sh
set -eu
export DOCKER_CONFIG=/share/homes/nasuser/.docker
DOCKER=/share/CACHEDEV1_DATA/.qpkg/container-station/bin/docker
IMAGE="${FILESEARCH_IMAGE:-filesearch:1.1.1}"
base=/share/Public/container/filesearch
"$DOCKER" run --rm --cpus 1 --memory 384m --entrypoint /tools/sist2 -e TESSDATA_PREFIX=/usr/share/tesseract-ocr/5/tessdata -e OMP_THREAD_LIMIT=1 -v "$base/sist2-4.2.3:/tools/sist2:ro" -v "$base/sist2:/index" -v "$base/demo:/nas/Public/container/filesearch/demo:ro" "$IMAGE" scan --threads 1 --thumbnail-count 1 --thumbnail-size 256 --thumbnail-quality 30 --content-size 1048576 --archive skip --ocr-lang chi_sim+eng --ocr-images --incremental --name 'FileSearch 接入验证示例（非业务索引）' --output /index/demo.sist2 /nas/Public/container/filesearch/demo
"$DOCKER" run --rm --cpus 1 --memory 384m --entrypoint /tools/sist2 -v "$base/sist2-4.2.3:/tools/sist2:ro" -v "$base/sist2:/index" "$IMAGE" sqlite-index --search-index /index/search.sist2 /index/demo.sist2
"$DOCKER" restart filesearch-sist2 >/dev/null 2>&1 || true
