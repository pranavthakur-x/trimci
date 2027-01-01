# /// script
# requires-python = ">=3.11"
# dependencies = ["pgserver==0.1.4", "psycopg[binary]==3.3.11"]
# ///
"""Exercise a disposable PostgreSQL design schema. Never reads DATABASE_URL."""
import argparse
import os
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from tempfile import TemporaryDirectory
from threading import Barrier

import pgserver
import psycopg
from psycopg.errors import CheckViolation, ForeignKeyViolation, UniqueViolation

HERE = Path(__file__).resolve().parent
MIGRATIONS = HERE.parents[3] / "internal/store/migrations"


def check(value, label):
    if not value:
        raise ValueError(label)


def reject(db, error, statement):
    try:
        with db.transaction():
            db.execute(statement)
    except error:
        return
    raise ValueError(f"expected {error.__name__}: {statement}")


def race(uri, statement, arguments):
    barrier = Barrier(len(arguments), timeout=10)

    def run(args):
        with psycopg.connect(uri, options="-c statement_timeout=5000") as db:
            barrier.wait()
            return db.execute(statement, args).fetchone()[0]

    with ThreadPoolExecutor(max_workers=len(arguments)) as pool:
        results = list(pool.map(run, arguments))
    check(results.count(True) == 1, f"expected exactly one winner: {results}")


def scopes(db):
    db.execute("""
        INSERT INTO binding VALUES ('a','p','github.com',42,'public'),
            ('b','p','github.com',42,'public'), ('a','i','github.com',42,'installed'),
            ('b','j','github.com',42,'installed'), ('b','other','github.com',7,'public');
        INSERT INTO grant_version VALUES
            ('a','p',1,'github.com',42,'public',NULL,NULL),
            ('b','p',1,'github.com',42,'public',NULL,NULL),
            ('a','i',1,'github.com',42,'installed',99,NULL),
            ('b','other',1,'github.com',7,'public',NULL,NULL);
        INSERT INTO report VALUES ('a','i',1,'r'), ('b','p',1,'r');
        INSERT INTO report_input VALUES ('a','i',1,'r','p',1);
    """)
    reject(db, UniqueViolation,
           "INSERT INTO grant_version VALUES ('b','j',1,'github.com',42,'installed',98,NULL)")
    reject(db, ForeignKeyViolation, "INSERT INTO report_input VALUES ('a','i',1,'r','other',1)")
    reject(db, CheckViolation, """
        INSERT INTO effect(workspace,binding,epoch,host,repo,mode,family,intent,state)
        VALUES ('a','p',1,'github.com',42,'public','draft','bad','pending')
    """)
    check(db.execute("SELECT count(*) FROM current_inputs").fetchone() == (2,), "visible inputs")
    db.execute("""
        UPDATE grant_version SET revoked_at=now() WHERE workspace='a' AND binding='p';
        INSERT INTO grant_version VALUES ('a','p',2,'github.com',42,'public',NULL,NULL)
    """)
    check(db.execute("SELECT workspace FROM current_inputs").fetchall() == [('b',)], "stale input")
    print("Scopes: public coexistence, installed ownership, cross-workspace FK and revocation passed")


def billing(db, uri):
    db.execute("INSERT INTO account(workspace, balance) VALUES ('a',1), ('b',1)")
    race(uri, "SELECT investigator_lld.reserve('a', %s)", [('case1',), ('case2',)])
    op = db.execute("SELECT operation FROM hold WHERE workspace='a'").fetchone()[0]
    check(not db.execute("SELECT reserve('a', %s)", (op,)).fetchone()[0], "duplicate admission")
    # Another live reservation ensures a double capture could pass balance checks.
    db.execute("UPDATE account SET balance=2 WHERE workspace='a'")
    check(db.execute("SELECT reserve('a','unrelated')").fetchone()[0], "second hold")
    race(uri, "SELECT investigator_lld.settle('a', %s, true)", [(op,), (op,)])
    check(db.execute("SELECT balance, held FROM account WHERE workspace='a'").fetchone() == (1, 1),
          "duplicate debit")
    check(db.execute("SELECT reserve('b','revoked')").fetchone()[0], "reservation")
    check(db.execute("SELECT settle('b','revoked',false)").fetchone()[0], "release")
    check(not db.execute("SELECT settle('b','revoked',true)").fetchone()[0], "late capture")
    check(db.execute("SELECT balance, held FROM account WHERE workspace='b'").fetchone() == (1, 0),
          "released balance")
    print("Credits: concurrent holds and captures, release and late capture passed")


def effects(db, uri):
    db.execute("""
        INSERT INTO effect(workspace,binding,epoch,host,repo,family,intent,state,lease_epoch,worker,expires)
        VALUES ('a','i',1,'github.com',42,'draft','first','claimed',1,'one',now()-interval '1s');
    """)
    check(not db.execute("SELECT begin_send('a','first','one',1)").fetchone()[0], "expired lease")
    db.execute("""
        UPDATE effect SET worker='two', lease_epoch=2, expires=now()+interval '30s'
        WHERE state='claimed' AND expires<=clock_timestamp()
    """)
    check(not db.execute("SELECT begin_send('a','first','one',1)").fetchone()[0], "stale worker")
    check(not db.execute("SELECT begin_send('a','first','two',1)").fetchone()[0], "reused worker ID")
    check(not db.execute("SELECT begin_send('a','first','one',2)").fetchone()[0], "wrong worker")
    race(uri, "SELECT investigator_lld.begin_send('a','first',%s,2)", [('two',), ('two',)])
    db.execute("""
        UPDATE effect SET expires=now()-interval '1s' WHERE state='sending';
        UPDATE effect SET state='unknown' WHERE state='sending' AND expires<=clock_timestamp();
        UPDATE grant_version SET revoked_at=now() WHERE workspace='a' AND binding='i';
        INSERT INTO grant_version VALUES ('b','j',1,'github.com',42,'installed',98,NULL);
    """)
    replacement = """
        INSERT INTO effect(workspace,binding,epoch,host,repo,family,intent,state)
        VALUES ('b','j',1,'github.com',42,'draft','replacement','pending')
    """
    check(db.execute("SELECT state FROM effect WHERE intent='first'").fetchone() == ("unknown",),
          "expired send was not quarantined")
    for state in ("unknown", "operator_hold", "open"):
        db.execute("UPDATE effect SET state=%s WHERE intent='first'", (state,))
        reject(db, UniqueViolation, replacement)
    db.execute("UPDATE effect SET state='closed' WHERE intent='first'")
    db.execute(replacement)
    db.execute("""
        UPDATE effect SET state='claimed',worker='three',lease_epoch=1,expires=now()+interval '30s'
        WHERE intent='replacement';
        UPDATE grant_version SET revoked_at=now() WHERE binding='j'
    """)
    check(not db.execute("SELECT begin_send('b','replacement','three',1)").fetchone()[0], "revocation")
    print("Effects: expired and competing sends, transfer, unresolved/open guard and revocation passed")


def exercise(ddl):
    # initdb rejects some inherited desktop locale names on macOS.
    os.environ["LC_ALL"] = "C"
    with TemporaryDirectory(prefix="trimci-lld-") as tmp:
        server = pgserver.get_server(Path(tmp) / "pg")
        try:
            uri = server.get_uri()
            with psycopg.connect(uri, autocommit=True) as db:
                print("Disposable PostgreSQL", db.info.server_version)
                for name in ("001_init.sql", "002_evidence.sql"):
                    db.execute((MIGRATIONS / name).read_text())
                db.execute(ddl)
                db.execute("SET search_path TO investigator_lld, public")
                scopes(db)
                billing(db, uri)
                effects(db, uri)
        finally:
            server.cleanup()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--mutations", action="store_true", help="also check four deliberately broken copies")
    options = parser.parse_args()
    original = (HERE / "contracts.sql").read_text()
    exercise(original)
    if options.mutations:
        for old, new, expected in [
            ("AND lease_epoch = generation", "", "reused worker ID"),
            ("ON investigator_lld.effect (host, repo, family)",
             "ON investigator_lld.effect (workspace, host, repo, family)", "expected UniqueViolation"),
            ("AND state = 'reserved';", ";", "expected exactly one winner"),
            ("AND s.revoked_at IS NOT NULL", "AND false", "stale input"),
        ]:
            check(original.count(old) == 1, f"unknown mutation target: {old}")
            try:
                exercise(original.replace(old, new))
            except ValueError as err:
                if not str(err).startswith(expected):
                    raise
                print(f"Detected mutation of {old}")
            else:
                raise ValueError(f"missed mutation of {old}")
