#!/usr/bin/env python3
"""Validate a Go-produced archive with the actual Python full_backup.py reader."""
from __future__ import annotations

import json
import sys
from pathlib import Path

from full_backup import _read_archive

if len(sys.argv) != 2:
    raise SystemExit("usage: validate_backup.py BACKUP_ZIP")
members = _read_archive(Path(sys.argv[1]).read_bytes())
manifest = json.loads(members["manifest.json"].decode("utf-8"))
print(json.dumps({
    "format": manifest["format"],
    "version": manifest["version"],
    "files": sorted(members),
    "contains": manifest.get("contains", {}),
}, sort_keys=True))
