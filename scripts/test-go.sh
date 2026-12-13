#!/bin/sh
# Keep the go test exit status even when generating the timing summary.
set -eu
suite=${1:?Expected unit or integration}
packages=${WATER_TEST_PACKAGES:-5}
parallel=${WATER_TEST_PARALLEL:-3}
shift || exit 2
case "$suite" in
  unit) target=./... ;;
  integration) target=./tests/integration/...; packages=1; parallel=1; set -- "$@" -tags=integration ;;
  *) echo "Expected unit or integration" >&2; exit 2 ;;
esac
for n in "$packages" "$parallel"; do
  case "$n" in ''|0*|*[!0-9]*) echo 'Expected positive test concurrency' >&2; exit 2 ;; esac
done

umask 077
dir=${WATER_REPORT_DIR:-"$PWD/reports/go"}
mkdir -p "$dir"
report=$(mktemp "$dir/$(date -u +%Y%m%dT%H%M%SZ)-$suite-XXXXXX")
echo "Water: suite=$suite packages=$packages parallel=$parallel report=$report"
code=0
go test -count=1 -v -p="$packages" -parallel="$parallel" "$@" "$target" >"$report" 2>&1 || code=$?
if [ "$code" -ne 0 ]; then
  cat "$report" >&2
  exit "$code"
fi
echo "Water: package results"
awk '/^ok[[:space:]]|^\?[[:space:]]/' "$report"
echo "Water: slowest tests and subtests (seconds, top 20)"
awk '$1=="---" && $2=="PASS:" && $4 ~ /^\([0-9.]+s\)/ {
  gsub(/[^0-9.]/,"",$4); sample[++n]=$4 " " $3
}
/^ok[[:space:]]/ {
  for(i=1;i<=n;i++) print sample[i],$2
  n=0
}' "$report" | LC_ALL=C sort -nr | head -n 20
