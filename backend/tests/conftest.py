"""Test-wide setup.

Point COMPOSE_DIR (the data folder) at a throwaway directory before any app
module is imported. Importing the app loads settings.json / registries.json
and may re-save them (e.g. encrypting old plain-text secrets), so tests must
never see the developer's real data folder.
"""

import os
import tempfile

_DATA_DIR = tempfile.mkdtemp(prefix="dockradar-test-data-")
os.environ["COMPOSE_DIR"] = _DATA_DIR
os.environ.pop("DOCKRADAR_SECRET_KEY", None)
