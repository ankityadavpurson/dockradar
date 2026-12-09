"""Generate enc:v1 test vectors with DockRadar v13's own SecretBox.

Run from the repo root (needs the backend's `cryptography` dependency):

    python internal/hub/secrets/testdata/gen_v1_vectors.py

Writes v1_vectors.json next to this file. The Go tests check that every
value decrypts to the same plaintext, proving v13 secrets survive the upgrade.
"""

import json
import os
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[3] / "backend"))

from app.core import secrets  # noqa: E402

PLAINTEXTS = [
    "x",
    "hunter2!",
    " leading and trailing spaces ",
    "ghp_" + "A" * 36,
    "ünïcødé 🔐 пароль",
    "exactly16bytes!!",
    "a" * 300,
]


def vectors(box):
    return [{"plain": p, "enc": box.encrypt(p)} for p in PLAINTEXTS]


def main():
    out = {}

    os.environ.pop(secrets.KEY_ENV, None)
    with tempfile.TemporaryDirectory() as d:
        box = secrets.SecretBox(Path(d))
        values = vectors(box)
        out["key_file"] = {
            "secret_key": (Path(d) / secrets.KEY_FILENAME).read_text(),
            "values": values,
        }

    passphrase = "a long passphrase from the environment"
    os.environ[secrets.KEY_ENV] = passphrase
    with tempfile.TemporaryDirectory() as d:
        out["env_passphrase"] = {"env": passphrase, "values": vectors(secrets.SecretBox(Path(d)))}

    from cryptography.fernet import Fernet
    fkey = Fernet.generate_key().decode()
    os.environ[secrets.KEY_ENV] = fkey
    with tempfile.TemporaryDirectory() as d:
        out["env_fernet_key"] = {"env": fkey, "values": vectors(secrets.SecretBox(Path(d)))}

    (HERE / "v1_vectors.json").write_text(json.dumps(out, indent=2, ensure_ascii=False) + "\n",
                                          encoding="utf-8")
    print("wrote", HERE / "v1_vectors.json")


if __name__ == "__main__":
    main()
