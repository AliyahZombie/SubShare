#!/usr/bin/env python3
"""Generate notices from downloaded, pinned module licenses; no vendored code."""
import hashlib, json, pathlib, subprocess
raw = subprocess.check_output(['go', 'mod', 'download', '-json', 'all'], text=True)
dec = json.JSONDecoder(); modules = []
while raw.strip():
    m, n = dec.raw_decode(raw.lstrip()); modules.append(m); raw = raw.lstrip()[n:]
rows = ['# Dependency licenses', '', 'Versions and checksums: `go.mod` / `go.sum`. Independent clean-room implementation. SubShare itself is licensed under the MIT License (see [LICENSE](../LICENSE)). Go is BSD-3-Clause; external PostgreSQL test tools use the PostgreSQL License and are not redistributed.', '', '| Module | Version | License |', '| --- | --- | --- |']
notices = ['# Third-party notices', '']
for m in modules:
    base = pathlib.Path(m['Dir'])
    fs = sorted(p for p in base.iterdir() if p.is_file() and p.name.lower().startswith(('license', 'copying', 'notice')))
    if not fs: raise SystemExit('Missing license: ' + m['Path'])
    content = '\n'.join(p.read_text(errors='replace') for p in fs)
    if 'Apache License' in content: kind='Apache-2.0'
    elif 'Mozilla Public License' in content: kind='MPL-2.0'
    elif 'Permission is hereby granted, free of charge' in content: kind='MIT'
    elif 'Redistribution and use in source and binary forms' in content: kind='BSD (see notice)'
    elif 'The author disclaims copyright' in content: kind='public domain blessing'
    else: kind='see full notice'
    rows.append(f"| {m['Path']} | {m['Version']} | {kind} |")
    notices += [f"## {m['Path']} {m['Version']}", '']
    for p in fs:
        data=p.read_text(errors='replace')
        notices += [f"{p.name}; SHA-256 {hashlib.sha256(p.read_bytes()).hexdigest()}", '', '```text', '\n'.join(line.rstrip() for line in data.splitlines()).rstrip(), '```', '']
pathlib.Path('docs/DEPENDENCIES.md').write_text('\n'.join(rows)+'\n')
pathlib.Path('docs/THIRD_PARTY_NOTICES.md').write_text('\n'.join(notices).rstrip()+'\n')
