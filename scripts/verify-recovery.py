# /// script
# requires-python = ">=3.11"
# dependencies = ["pgserver==0.1.4"]
# ///
"""Exercise the actual backup scripts against two private disposable clusters."""
from contextlib import ExitStack
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

import pgserver

ROOT = Path(__file__).resolve().parents[1]


def main():
    os.environ["LC_ALL"] = "C"
    binaries = Path(pgserver.__file__).parent / "pginstall" / "bin"
    with TemporaryDirectory() as tmp, ExitStack() as stack:
        def cluster(name):
            server = pgserver.get_server(Path(tmp) / name)
            stack.callback(server.cleanup)
            return server.get_uri()

        source, destination = cluster("source"), cluster("destination")
        if source == destination:
            raise RuntimeError("Expected isolated clusters")
        env = {**os.environ, "PATH": f"{binaries}:{os.environ['PATH']}",
               "BACKUP_DIR": tmp, "DATABASE_URL": source}

        def sql(uri, query):
            return subprocess.check_output(
                ["psql", "-XAtq", "-v", "ON_ERROR_STOP=1", uri], input=query,
                env=env, text=True, cwd=ROOT).strip()

        for path in sorted((ROOT / "internal/store/migrations").glob("*.sql")):
            sql(source, path.read_text())
        sql(source, """INSERT INTO job_queue(id,kind,request_id,payload_json,attempt,max_attempts)
              VALUES('drill','evidence_history','fixture','{"page":42}',7,12);""")
        subprocess.run(["bash", "scripts/backup-postgres.sh"], env=env, cwd=ROOT, check=True)
        archive, = Path(tmp).glob("*.dump")
        restore = ["bash", "scripts/restore-postgres.sh", str(archive)]
        env["DATABASE_URL"] = destination
        subprocess.run(restore, check=True, cwd=ROOT, env=env)
        query = """SELECT kind, state, payload_json->>'page', attempt, max_attempts
                   FROM job_queue WHERE id='drill'"""
        if sql(destination, query) != "evidence_history|available|42|7|12":
            raise RuntimeError("Queue cursor lost during restore")
        with archive.open("ab") as stream:
            stream.write(b"corrupt")
        bad = subprocess.run(restore, cwd=ROOT, env=env, capture_output=True)
        if bad.returncode == 0 or b"FAILED" not in bad.stdout + bad.stderr:
            raise RuntimeError("Corrupt archive did not fail checksum validation")
        print("Restored queue cursor and rejected a corrupted backup.")


if __name__ == "__main__":
    main()
