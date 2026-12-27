#!/usr/bin/env bash
# Smoke-tests a Hugo build in ./public through the Worker, served locally by
# `wrangler dev`. CI runs it once per variant it builds.
#
#   scripts/smoke-test.sh production|staging
#
# Needs wrangler on PATH and a built site in ./public.
set -euo pipefail

variant=${1:?usage: smoke-test.sh production|staging}
port=${SMOKE_PORT:-8787}
base="http://127.0.0.1:$port"
log=$(mktemp)

wrangler dev --ip 127.0.0.1 --port "$port" --show-interactive-dev-session=false >"$log" 2>&1 &
pid=$!
# Stop wrangler and its workerd child, so the next run can bind the port.
trap 'pkill -P $pid 2>/dev/null || true; kill $pid 2>/dev/null || true; wait $pid 2>/dev/null || true; echo "--- wrangler dev log"; cat "$log"' EXIT
ready=
for _ in $(seq 1 60); do
  kill -0 $pid 2>/dev/null || { echo "wrangler dev exited"; exit 1; }
  curl -fsS -o /dev/null "$base/" 2>/dev/null && { ready=1; break; }
  sleep 1
done
[ -n "$ready" ] || { echo "wrangler dev did not answer on $base"; exit 1; }

# Save output before grepping: `curl | grep -q` under pipefail exits 23 when
# grep closes the pipe early.
for path in / /favicon.svg /og.png; do
  code=$(curl -fsS -o /dev/null -w '%{http_code}' "$base$path")
  echo "GET $path -> $code"
  test "$code" = 200
done

echo "www redirects to the apex ..."
location=$(curl -sS -o /dev/null -H 'Host: www.rootcellar.dk' -w '%{http_code} %{redirect_url}' "$base/")
[[ $location =~ ^301\ https?://rootcellar\.dk/$ ]] || { echo "www answered: $location"; exit 1; }

echo "Security headers ..."
headers=$(curl -fsSI "$base/" | tr -d '\r')
grep -qi '^strict-transport-security: max-age=31536000; includeSubDomains' <<<"$headers"
grep -qi "^content-security-policy: default-src 'self'" <<<"$headers"

echo "Missing page returns 404 ..."
code=$(curl -s -o /dev/null -w '%{http_code}' "$base/ci-smoke-missing")
test "$code" = 404

page=$(curl -fsS "$base/")
echo "No inline scripts or styles (the CSP blocks them) ..."
if grep -Eq '<script>|<script type="?(module|text/javascript)"?>|<style|style=' <<<"$page"; then
  echo "Homepage has inline script or style"; exit 1
fi

echo "Fingerprinted assets are cached as immutable ..."
css=$(grep -Eo -m 1 '/css/main\.min\.[0-9a-f]+\.css' <<<"$page")
css_headers=$(curl -fsSI "$base$css" | tr -d '\r')
grep -qi '^cache-control: public, max-age=31536000, immutable' <<<"$css_headers"

robots=$(curl -fsS "$base/robots.txt")
if [ "$variant" = staging ]; then
  echo "Staging build is not indexable ..."
  grep -q '^Disallow: /$' <<<"$robots"
  grep -Eq '<meta name="?robots"? content="?noindex' <<<"$page"
else
  echo "Production build is indexable ..."
  grep -q '^Allow: /$' <<<"$robots"
  if grep -q noindex <<<"$page"; then echo "Production page has noindex"; exit 1; fi
fi
echo "Smoke test passed ($variant)."
