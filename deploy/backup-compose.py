#!/usr/bin/env python3
import json
import os
import re
import shutil
import sqlite3
import subprocess
import sys
import tarfile
import tempfile
import time
from contextlib import closing, contextmanager
from pathlib import Path, PurePosixPath
from urllib.parse import urlsplit


class BackupError(Exception):
    pass


def docker(*args):
    result = subprocess.run(
        ("docker", *args), stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        text=True, check=False,
    )
    if result.returncode:
        raise BackupError("a Docker command failed")
    return result.stdout


def compose(*args):
    command = ["compose", "-p", os.environ["NEW_API_COMPOSE_PROJECT"],
               "-f", os.environ["NEW_API_COMPOSE_FILE"]]
    overlay = os.environ.get("NEW_API_COMPOSE_OVERRIDE")
    if overlay:
        command.extend(("-f", overlay))
    return docker(*command, *args)


def configured_storage(services):
    app = services["new-api"]
    env = app.get("environment", {})
    dsn = env.get("SQL_DSN") or ""
    if env.get("LOG_SQL_DSN") and env["LOG_SQL_DSN"] != dsn:
        raise BackupError("a separate log database requires a custom backup program")
    if set(v["target"] for v in app.get("volumes", []) if not v.get("read_only")) != {"/data", "/app/logs"}:
        raise BackupError("the built-in backup requires /data and /app/logs as the only writable mounts")
    if not dsn:
        path = (env.get("SQLITE_PATH") or "one-api.db").split("?", 1)[0]
        path = PurePosixPath(path.removeprefix("file:"))
        if not path.is_absolute():
            path = PurePosixPath("/data") / path
        if not path.is_relative_to("/data") or ".." in path.parts or path == PurePosixPath("/data"):
            raise BackupError("the SQLite database must be inside /data")
        return "sqlite", str(path.relative_to("/data"))

    if dsn.startswith(("postgres://", "postgresql://")):
        address = urlsplit(dsn)
        if address.hostname == "postgres" and address.port in (None, 5432):
            engine, target = "postgres", "/var/lib/postgresql/data"
        else:
            raise BackupError("external PostgreSQL requires a custom backup program")
    elif re.fullmatch(r".+@tcp\(mysql(?::3306)?\)/[^?]+(?:\?.*)?", dsn):
        engine, target = "mysql", "/var/lib/mysql"
    else:
        raise BackupError("this database connection requires a custom backup program")

    service = services.get(engine, {})
    image = service.get("image", "")
    if not re.fullmatch(r"(?:docker\.io/(?:library/)?)?" + engine + r"(?::[\w.-]+)?(?:@sha256:[a-f0-9]{64})?", image):
        raise BackupError("the built-in backup requires a dedicated official database service")
    if service.get("command") or service.get("entrypoint"):
        raise BackupError("custom database startup requires a custom backup program")
    mounts = [v["target"] for v in service.get("volumes", []) if not v.get("read_only")]
    if mounts != [target]:
        raise BackupError("the database service must use a single dedicated data mount")
    return engine, target


def container(service):
    ids = compose("ps", "--all", "--quiet", service).split()
    if len(ids) != 1:
        raise BackupError(f"expected one {service} container")
    return ids[0], json.loads(docker("inspect", ids[0]))[0]


def mount_directory(info, target):
    mounts = [m for m in info["Mounts"] if m["Destination"] == target]
    if len(mounts) != 1 or mounts[0]["Type"] not in ("bind", "volume") or not mounts[0]["RW"]:
        raise BackupError(f"{target} must use writable local storage")
    mount = mounts[0]
    if mount["Type"] == "volume" and mount["Driver"] != "local":
        raise BackupError("the backup program requires a local Docker volume")
    source = Path(mount["Source"])
    if not source.is_absolute() or source != source.resolve() or not source.is_dir() or source.is_mount() or source.parent == Path("/"):
        raise BackupError(f"{target} must be a dedicated local directory")
    return source


@contextmanager
def stopped_database(engine, db):
    if engine == "sqlite":
        yield
        return
    if not db["State"]["Running"]:
        raise BackupError("the database must be running before taking or restoring a snapshot")
    try:
        compose("stop", "--timeout", "90", engine)
        state = json.loads(docker("inspect", db["Id"]))[0]["State"]
        if state["Running"] or state["OOMKilled"] or state["ExitCode"] != 0:
            raise BackupError("the database did not shut down cleanly")
        yield
    finally:
        compose("start", engine)
        command = ["pg_isready", "--quiet"] if engine == "postgres" else ["mysqladmin", "--silent", "ping"]
        for _ in range(45):
            try:
                compose("exec", "-T", engine, *command)
                break
            except BackupError:
                time.sleep(2)
        else:
            raise BackupError("the database did not become ready after restarting")


def regular_file(member):
    if not (member.isdir() or member.isreg()):
        raise BackupError("snapshot storage contains an unsupported file type")
    return member


def check_sqlite(file):
    if not file.is_file():
        raise BackupError("SQLite database file is missing")
    with closing(sqlite3.connect(file.as_uri() + "?mode=ro", uri=True)) as db:
        if db.execute("PRAGMA quick_check").fetchall() != [("ok",)]:
            raise BackupError("SQLite integrity check failed")


def unpack(archive, destination, driver):
    with tarfile.open(archive, "r:gz") as snapshot:
        members = snapshot.getmembers()
        names = set()
        roots = {"data", "logs", "manifest.json"}
        if driver != "sqlite":
            roots.add("database")
        for member in members:
            name = PurePosixPath(member.name)
            if (not name.parts or name.is_absolute() or ".." in name.parts
                or name.parts[0] not in roots or name in names):
                raise BackupError("invalid snapshot archive entry")
            regular_file(member)
            names.add(name)
        options = {"filter": "fully_trusted"} if hasattr(tarfile, "fully_trusted_filter") else {}
        snapshot.extractall(destination, members=members, numeric_owner=True, **options)
    manifest = json.loads((destination / "manifest.json").read_text())
    if manifest["engine"] != driver or not all((destination / name).is_dir() for name in roots - {"manifest.json"}):
        raise BackupError("snapshot storage does not match this deployment")
    if driver == "sqlite":
        path = PurePosixPath(manifest["sqlite"])
        if path.is_absolute() or ".." in path.parts:
            raise BackupError("invalid SQLite path in snapshot")
        check_sqlite(destination / "data" / path)
    elif driver == "postgres" and not (destination / "database" / "PG_VERSION").is_file():
        raise BackupError("PostgreSQL control files are missing")
    elif driver == "mysql" and not (destination / "database" / "mysql").is_dir():
        raise BackupError("MySQL system tables are missing")
    return manifest


def replace_directories(sources, stage):
    # Stage every replacement before moving any live directory.
    with_staging = {}
    replaced = []
    safe_cleanup = True
    try:
        for name, source in sources.items():
            directory = Path(tempfile.mkdtemp(prefix=".new-api-restore-", dir=source.parent))
            with_staging[name] = directory
            shutil.copytree(stage / name, directory / "next", copy_function=shutil.copy2)
            for item in [stage / name, *(stage / name).rglob("*")]:
                info = item.stat()
                os.chown(directory / "next" / item.relative_to(stage / name), info.st_uid, info.st_gid)
        try:
            for name, source in sources.items():
                directory = with_staging[name]
                source.rename(directory / "previous")
                replaced.append(name)
                (directory / "next").rename(source)
        except OSError:
            safe_cleanup = False
            for name in reversed(replaced):
                source, directory = sources[name], with_staging[name]
                if source.exists():
                    source.rename(directory / "next")
                (directory / "previous").rename(source)
            safe_cleanup = True
            raise
    finally:
        if safe_cleanup:
            for directory in with_staging.values():
                shutil.rmtree(directory)


def main():
    action, *paths = sys.argv[1:]
    if action not in ("check", "backup", "verify", "restore") or len(paths) != (action != "check"):
        raise BackupError("expected check or backup|verify|restore SNAPSHOT")
    services = json.loads(compose("config", "--format", "json"))["services"]
    driver, database_path = configured_storage(services)
    if action == "check":
        print(f"Built-in backup: {driver}")
        return
    archive = Path(paths[0]).resolve()
    if action == "verify":
        with tempfile.TemporaryDirectory(prefix="new-api-verify-") as directory:
            unpack(archive, Path(directory), driver)
        return

    _, app = container("new-api")
    if app["State"]["Running"]:
        raise BackupError("stop new-api before taking or restoring a snapshot")
    installed_env = dict(item.split("=", 1) for item in app["Config"]["Env"])
    configured_env = services["new-api"].get("environment", {})
    for key in ("SQL_DSN", "LOG_SQL_DSN", "SQLITE_PATH"):
        if (installed_env.get(key) or "") != (configured_env.get(key) or ""):
            raise BackupError("the application database configuration changed after deployment")
    if {m["Destination"] for m in app["Mounts"] if m["RW"]} != {"/data", "/app/logs"}:
        raise BackupError("the application container has unexpected writable mounts")
    sources = {"data": mount_directory(app, "/data"), "logs": mount_directory(app, "/app/logs")}
    manifest = {"engine": driver}
    db = None
    if driver == "sqlite":
        manifest["sqlite"] = database_path
    else:
        _, db = container(driver)
        writable = {m["Destination"] for m in db["Mounts"] if m["RW"]}
        if writable != {database_path}:
            raise BackupError("the database container has unexpected writable mounts")
        sources["database"] = mount_directory(db, database_path)
        manifest["database_image"] = db["Image"]
    manifest["mounts"] = {name: str(source) for name, source in sources.items()}
    for name, source in sources.items():
        if any(name != other and source.is_relative_to(location) for other, location in sources.items()):
            raise BackupError("snapshot directories must not overlap")

    with tempfile.TemporaryDirectory(prefix="new-api-snapshot-") as directory:
        staging = Path(directory)
        if action == "backup":
            metadata = staging / "manifest.json"
            metadata.write_text(json.dumps(manifest))

            def archive_entry(member):
                if (driver == "mysql" and member.issym() and member.name == "database/mysql.sock"
                    and member.linkname in ("/run/mysqld/mysqld.sock", "/var/run/mysqld/mysqld.sock")):
                    return None
                return regular_file(member)

            with stopped_database(driver, db), archive.open("xb") as file, tarfile.open(fileobj=file, mode="w:gz") as snapshot:
                for name, source in sources.items():
                    snapshot.add(source, arcname=name, filter=archive_entry)
                snapshot.add(metadata, arcname="manifest.json")
        else:
            if unpack(archive, staging, driver) != manifest:
                raise BackupError("snapshot image or mounts do not match this deployment")
            with stopped_database(driver, db):
                replace_directories(sources, staging)


if __name__ == "__main__":
    os.umask(0o077)
    try:
        main()
    except BackupError as error:
        print(f"Backup: {error}", file=sys.stderr)
        sys.exit(1)
    except (OSError, KeyError, ValueError, sqlite3.Error, tarfile.TarError):
        print("Backup: storage or archive validation failed", file=sys.stderr)
        sys.exit(1)
