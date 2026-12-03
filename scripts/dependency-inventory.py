#!/usr/bin/env python3
"""Inventory locked dependencies and copy locally available license notices.
Run after npm ci and go mod download; no keys or application data are read.
"""
import csv
import json
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / 'docs' / 'third-party'
OUT.mkdir(parents=True, exist_ok=True)

def notices(directory):
    if not directory or not Path(directory).is_dir():
        return []
    return sorted(p for p in Path(directory).iterdir() if p.is_file() and
                  p.name.upper().startswith(('LICENSE', 'LICENCE', 'COPYING', 'NOTICE')))

def identify(files):
    text = ' '.join('\n'.join(p.read_text(errors='replace') for p in files).lower().split())
    if 'mozilla public license' in text and '2.0' in text:
        return 'MPL-2.0'
    if 'apache license' in text and 'version 2.0' in text:
        return 'Apache-2.0'
    if 'permission is hereby granted, free of charge' in text:
        return 'MIT'
    if 'redistribution and use in source and binary forms' in text:
        return 'BSD-3-Clause' if 'neither the name' in text else 'BSD-2-Clause'
    if 'isc license' in text or 'permission to use, copy, modify, and/or distribute' in text or 'permission to use, copy, modify, and distribute this software' in text:
        return 'ISC'
    return 'REVIEW'

raw = subprocess.check_output(['go', 'list', '-m', '-json', 'all'], cwd=ROOT/'backend', text=True)
decoder = json.JSONDecoder()
modules = []
while raw.strip():
    module, end = decoder.raw_decode(raw.lstrip())
    modules.append(module)
    raw = raw.lstrip()[end:]
rows = []
bundles = []
for m in modules:
    if m.get('Main'):
        continue
    files = notices(m.get('Dir'))
    rows.append(['Go', m['Path'], m.get('Version', ''), identify(files),
                 'transitive' if m.get('Indirect') else 'direct',
                 ', '.join(p.name for p in files) or 'not available locally'])
    for p in files:
        bundles.append(f"\n{'='*72}\nGo {m['Path']} {m.get('Version', '')} / {p.name}\n{'='*72}\n{p.read_text(errors='replace')}\n")
lock = json.loads((ROOT/'frontend/package-lock.json').read_text())
for location, data in lock['packages'].items():
    if not location or data.get('link'):
        continue
    files = notices(ROOT/'frontend'/location)
    name = location.rsplit('node_modules/', 1)[-1]
    license_id = data.get('license') or identify(files)
    if isinstance(license_id, dict):
        license_id = license_id.get('type', 'REVIEW')
    rows.append(['npm', name, data.get('version', ''), license_id,
                 'development' if data.get('dev') else 'production graph',
                 ', '.join(p.name for p in files) or 'not available locally'])
    for p in files:
        bundles.append(f"\n{'='*72}\nnpm {name} {data.get('version', '')} / {p.name}\n{'='*72}\n{p.read_text(errors='replace')}\n")
with (OUT/'DEPENDENCIES.csv').open('w', newline='') as f:
    writer = csv.writer(f)
    writer.writerow(['ecosystem', 'component', 'version', 'license', 'scope', 'local_notice_files'])
    writer.writerows(rows)
(OUT/'LICENSE_NOTICES.txt').write_text('Third-party license and notice texts collected from local dependency distributions.\nThe dependency inventory may include optional and development-only packages.\n' + ''.join(bundles))
print(f'Inventoried {len(rows)} dependency entries; REVIEW: {sum(r[3] == "REVIEW" for r in rows)}')
for row in rows:
    if row[3] == 'REVIEW':
        print('REVIEW:', row[0], row[1], row[2])
