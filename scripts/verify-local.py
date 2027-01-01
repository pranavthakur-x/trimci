# /// script
# requires-python = ">=3.11"
# dependencies = ["pgserver==0.1.4"]
# ///
"""Run the local qualification checks with a disposable PostgreSQL instance."""
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

import pgserver

ROOT = Path(__file__).resolve().parents[1]


def run(*args, env=None):
    print("+", *args, flush=True)
    subprocess.run(args, cwd=ROOT, env=env, check=True)


def main():
    os.environ["LC_ALL"] = "C"
    run("go", "vet", "./cmd/...", "./internal/...")
    with TemporaryDirectory() as tmp:
        server = pgserver.get_server(Path(tmp) / "db")
        try:
            run("go", "test", "-race", "-count=1", "./...",
                env={**os.environ, "TEST_DATABASE_URL": server.get_uri()})
        finally:
            server.cleanup()
    run("uv", "run", "scripts/verify-recovery.py")
    run("uv", "run", "docs/research/lld/production/verify.py")
    run("uv", "run", "docs/research/lld/production/verify_db.py", "--mutations")
    run("npm", "--prefix", "web", "run", "lint")
    run("npm", "--prefix", "web", "run", "build")


if __name__ == "__main__":
    main()
