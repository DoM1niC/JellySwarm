#!/usr/bin/env bash
# Erzeugt ../golden-*.jsonl.gz neu: Fälle aus cases.py laufen in einem Wegwerf-Container durch die DLLs des Jellyfin-Abbilds.
# Belegt dabei wie scripts/fern.sh einen der gemeinsamen Plätze.
set -euo pipefail
cd "$(dirname "$0")"
PRUEF_HOST="${PRUEF_HOST:-ms-s1-max}"; VERSION="${VERSION:-12.4}"
sperre="${XDG_RUNTIME_DIR:-/tmp}/instant-server-fern"
while :; do
  for ((n = 1; n <= ${PLAETZE:-2}; n++)); do exec 9>"$sperre.$n"; flock -n 9 && break 2; done
  sleep 2
done
abbild=instant-server-gold:$VERSION; name=instant-gold-$$; tmp=$(mktemp -d)
trap 'rm -rf "$tmp"; ssh -n -T -o BatchMode=yes "$PRUEF_HOST" "docker rm -f $name; docker rmi $abbild" >/dev/null 2>&1 || true' EXIT
python3 cases.py .. "$tmp/matrix.jsonl" 0 0
python3 cases.py .. "$tmp/fuzz.jsonl" 1000 1
python3 cases.py .. "$tmp/missing.jsonl" 600 2 missing
cp Program.cs gold.csproj "$tmp"; mkdir "$tmp/daten"; cp ../*.json "$tmp/daten"
printf 'FROM jellyfin/jellyfin:%s AS j\nFROM mcr.microsoft.com/dotnet/sdk:10.0\nCOPY --from=j /jellyfin /j\n' "$VERSION" |
  ssh -T -o BatchMode=yes "$PRUEF_HOST" "docker build -q -t $abbild - >&2"
tar -czf - -C "$tmp" . | ssh -T -o BatchMode=yes "$PRUEF_HOST" "docker run -i --rm --init --name $name --cpus 4 --cpu-shares 512 --memory 3g -w /w $abbild bash -c '
  tar -xzf - --no-same-owner && dotnet build -c Release -o /aus -v q >&2 && for f in *.jsonl; do dotnet /aus/gold.dll daten \$f \${f%.jsonl}.txt >&2; done && tar -czf - *.txt'" | tar -xzf - -C "$tmp"
python3 - "$tmp" <<'PY'
import gzip, json, sys
for name in ('matrix', 'fuzz', 'missing'):
    cases = open(f'{sys.argv[1]}/{name}.jsonl', encoding='utf-8').read().split('\n')[:-1]
    results = open(f'{sys.argv[1]}/{name}.txt', encoding='utf-8', newline='\n').read().split('\n')[:-1]
    assert len(cases) == len(results)
    n = 0
    with open(f'../golden-{name}.jsonl.gz', 'wb') as raw, gzip.GzipFile(fileobj=raw, mode='wb', mtime=0, filename='') as z:
        for c, w in zip(cases, results):
            if w == 'X' or name == 'missing' and 'E' in [x.split('\t')[0] for x in w.split('\t#\t')[:2]]:
                continue  # vom Original nicht lesbar oder abgestürzt
            z.write((json.dumps(json.loads(c) | {'w': w}, separators=(',', ':'), ensure_ascii=False) + '\n').encode())
            n += 1
    print(name, n)
PY
