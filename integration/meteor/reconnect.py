"""Run the Meteor native observer test against a disposable FerretDB server."""

import asyncio
import os
from pathlib import Path
import shutil
import socket
import sys
import tempfile
import uuid
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit


class MongoProxy:
    def __init__(self, backend_port):
        self.backend_port = backend_port
        self.online = True
        self.connections = set()

    async def forward(self, incoming, client):
        if not self.online:
            client.close()
            return
        self.connections.add(client)
        upstream = None
        try:
            outgoing, upstream = await asyncio.open_connection("127.0.0.1", self.backend_port)
            if client.is_closing():
                return

            async def copy(reader, writer):
                while data := await reader.read(65536):
                    writer.write(data)
                    await writer.drain()

            tasks = [asyncio.create_task(copy(incoming, upstream)),
                     asyncio.create_task(copy(outgoing, client))]
            _, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
            for task in pending:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)
        finally:
            self.connections.discard(client)
            client.close()
            if upstream is not None:
                upstream.close()

    async def control(self, reader, writer):
        request = await reader.readuntil(b"\r\n\r\n")
        method, path, _ = request.splitlines()[0].split()
        status = "404 Not Found"
        if method == b"POST" and path in {b"/disconnect", b"/reconnect"}:
            self.online = path == b"/reconnect"
            if not self.online:
                for client in tuple(self.connections):
                    client.transport.abort()
            status = "204 No Content"
        writer.write(f"HTTP/1.1 {status}\r\nConnection: close\r\nContent-Length: 0\r\n\r\n".encode())
        await writer.drain()
        writer.close()


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


async def stop(process):
    if process.returncode is None:
        process.terminate()
        try:
            await asyncio.wait_for(process.wait(), 10)
        except asyncio.TimeoutError:
            process.kill()
            await process.wait()


def documentdb_target(uri, ca_file):
    """Use the URI's database and authentication options on the local proxy."""
    upstream = urlsplit(uri)
    if (upstream.scheme != "mongodb" or not upstream.hostname or
            "," in upstream.hostname or not upstream.path.startswith("/") or
            len(upstream.path) < 2 or "/" in upstream.path[1:]):
        raise ValueError("TEST_DOCUMENTDB_MONGO_URL must name one endpoint and a test database")
    if not ca_file:
        raise ValueError("TEST_DOCUMENTDB_CA_FILE is required with TEST_DOCUMENTDB_MONGO_URL")
    host = upstream.hostname
    if ":" in host:
        host = f"[{host}]"
    arguments = [
        "--mode=proxy",
        f"--proxy-addr={host}:{upstream.port or 27017}",
        f"--proxy-tls-ca-file={ca_file}",
    ]
    userinfo, at, _ = upstream.netloc.rpartition("@")
    settings = [
        (key, value) for key, value in parse_qsl(upstream.query, keep_blank_values=True)
        if not key.lower().startswith(("tls", "ssl"))
        and key.lower() not in ("directconnection", "serverselectiontimeoutms")
    ]
    settings += [("directConnection", "true"), ("serverSelectionTimeoutMS", "5000")]

    def connection_string(port):
        return urlunsplit(("mongodb", f"{userinfo}{at}127.0.0.1:{port}",
                           upstream.path, urlencode(settings), ""))

    return arguments, connection_string


async def run(binary, meteor, work):
    fixture = Path(__file__).resolve().parent
    app = work / "app"
    config = app / ".meteor"
    config.mkdir(parents=True)
    (config / "release").write_text("METEOR@3.6.3\n")
    (config / "packages").write_text("meteor-base\nmongo\necmascript\n")
    shutil.copyfile(fixture / "versions", config / "versions")
    shutil.copyfile(fixture / "package.json", app / "package.json")
    server = app / "server"
    server.mkdir()
    shutil.copyfile(fixture / "observer.js", server / "observer.js")

    backend_port, app_port = free_port(), free_port()
    run_id = uuid.uuid4().hex
    backend_env = dict(os.environ)
    documentdb_url = backend_env.pop("TEST_DOCUMENTDB_MONGO_URL", "")
    ca_file = backend_env.pop("TEST_DOCUMENTDB_CA_FILE", "")
    install = await asyncio.create_subprocess_exec(
        meteor, "npm", "install", "--ignore-scripts", "--no-audit", "--no-fund",
        cwd=app, env=backend_env,
    )
    try:
        if await asyncio.wait_for(install.wait(), 180):
            return 1
    except asyncio.TimeoutError:
        print("Meteor fixture dependency installation timed out", file=sys.stderr)
        return 1
    finally:
        await stop(install)

    postgres_url = backend_env.get("TEST_POSTGRESQL_URL")
    if documentdb_url:
        handler, connection_string = documentdb_target(documentdb_url, ca_file)
    elif postgres_url:
        handler = ["--handler=postgresql"]
        backend_env["FERRETDB_POSTGRESQL_URL"] = postgres_url
    else:
        data = work / "database"
        data.mkdir()
        handler = ["--handler=sqlite", f"--sqlite-url=file:{data}/"]
    if not documentdb_url:
        handler.append("--repl-set-name=meteor-test")

        def connection_string(port):
            return (f"mongodb://127.0.0.1:{port}/meteor_test_{run_id}"
                    "?directConnection=true&serverSelectionTimeoutMS=5000")

    database = await asyncio.create_subprocess_exec(
        binary, *handler,
        f"--state-dir={work}", f"--listen-addr=127.0.0.1:{backend_port}",
        "--debug-addr=-", "--log-level=error",
        env=backend_env,
    )
    try:
        for attempt in range(100):
            if database.returncode is not None:
                raise RuntimeError("FerretDB exited before accepting connections")
            try:
                _, writer = await asyncio.open_connection("127.0.0.1", backend_port)
                writer.close()
                await writer.wait_closed()
                break
            except ConnectionRefusedError:
                if attempt == 99:
                    raise
                await asyncio.sleep(.05)

        proxy = MongoProxy(backend_port)
        mongo_listener = await asyncio.start_server(proxy.forward, "127.0.0.1", 0)
        control_listener = await asyncio.start_server(proxy.control, "127.0.0.1", 0)
        async with mongo_listener, control_listener:
            proxy_port = mongo_listener.sockets[0].getsockname()[1]
            control_port = control_listener.sockets[0].getsockname()[1]
            env = {**backend_env,
                   "ROOT_URL": f"http://127.0.0.1:{app_port}",
                   "PORT": str(app_port),
                   "BIND_IP": "127.0.0.1",
                   "MONGO_URL": connection_string(proxy_port),
                   "DIRECT_MONGO_URL": connection_string(backend_port),
                   "RECONNECT_RUN_ID": run_id,
                   "PROXY_CONTROL_URL": f"http://127.0.0.1:{control_port}",
                   "METEOR_REACTIVITY_ORDER": "changeStreams"}
            env.pop("MONGO_OPLOG_URL", None)
            app_process = await asyncio.create_subprocess_exec(
                meteor, "run", "--once", "--port", f"127.0.0.1:{app_port}", cwd=app, env=env,
            )
            try:
                return await asyncio.wait_for(app_process.wait(), 180)
            except asyncio.TimeoutError:
                print("Meteor did not finish the reconnect test within 180 seconds", file=sys.stderr)
                return 1
            finally:
                await stop(app_process)
    finally:
        await stop(database)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="ferretdb-meteor-") as directory:
        sys.exit(asyncio.run(run(*sys.argv[1:], Path(directory))))
