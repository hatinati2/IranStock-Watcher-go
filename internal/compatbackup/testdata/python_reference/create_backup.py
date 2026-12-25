#!/usr/bin/env python3
"""Create a genuine Python full_backup.py v1 archive for Go compatibility tests."""
from __future__ import annotations

import json
import sys
from pathlib import Path

from full_backup import create_full_backup

if len(sys.argv) != 7:
    raise SystemExit("usage: create_backup.py MANAGER_DB USER_BOT_DB CONFIG ENV_JSON APP_VERSION OUTPUT_ZIP")

manager_db, user_bot_db, config_path, environment_path, app_version, output_path = sys.argv[1:]
environment = json.loads(Path(environment_path).read_text(encoding="utf-8"))
payload = create_full_backup(
    manager_db_path=manager_db,
    user_bot_db_path=user_bot_db,
    user_bot_config_path=config_path,
    environment=environment,
    app_version=app_version,
)
Path(output_path).write_bytes(payload)
