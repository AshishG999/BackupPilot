#!/usr/bin/env python3
"""End-to-end test for BackupPilot against real databases (stdlib only).

    docker compose -f test/docker-compose.e2e.yml up -d
    python3 test/e2e.py
"""
import hashlib, http.cookiejar, json, re, subprocess, sys, time, urllib.request, urllib.error

BASE = "http://127.0.0.1:18080"
S3 = "http://127.0.0.1:19000"  # test/s3server; unsigned GETs are allowed for inspection
PROJECT = "bp-e2e"
NEWPW = "Sup3r-Secure-Passw0rd!"

jar = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
failures = []


def req(method, path, body=None, csrf=True, raw=False):
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(BASE + "/api" + path, data=data, method=method)
    if data is not None:
        r.add_header("Content-Type", "application/json")
    if csrf:
        r.add_header("X-Requested-With", "BackupPilot")
    try:
        with opener.open(r, timeout=120) as resp:
            b = resp.read()
            return resp.status, (b if raw else (json.loads(b) if b else None))
    except urllib.error.HTTPError as e:
        b = e.read()
        try:
            return e.code, json.loads(b)
        except Exception:
            return e.code, b.decode(errors="replace")


def check(name, cond, detail=""):
    print(("  PASS " if cond else "  FAIL ") + name + ("" if cond else f"  -> {detail}"))
    if not cond:
        failures.append(name)


def sh(svc, cmd):
    out = subprocess.run(["docker", "compose", "-p", PROJECT, "exec", "-T", svc, "sh", "-c", cmd], capture_output=True, text=True)
    return out.stdout.strip() + out.stderr.strip()


def s3get(path):
    try:
        with urllib.request.urlopen(S3 + path, timeout=30) as resp:
            return resp.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        return e.read().decode(errors="replace")


def s3keys(prefix):
    return re.findall(r"<Key>([^<]+)</Key>", s3get(f"/backups?list-type=2&prefix={prefix}"))


R = "redis-cli -a 'redis pw' --no-auth-warning"
V = "valkey-cli --user backup --pass bk-pw --no-auth-warning"


def redis_seed(cli, n):
    """n string keys + one of every other type + a key with a TTL, in db0; 50 keys in db3."""
    script = ("for i=1,ARGV[1] do redis.call('SET','k:'..i,i) end "
              "redis.call('HSET','h','a','1','b','2') redis.call('RPUSH','l','x','y','z') redis.call('SADD','s','m1','m2') "
              "redis.call('ZADD','z',1,'one',2,'two') redis.call('XADD','st','*','f','v') redis.call('SET','ttl','v','EX',86400) return 1")
    return sh(cli[0], f"{cli[1]} EVAL \"{script}\" 0 {n} && {cli[1]} -n 3 EVAL \"for i=1,50 do redis.call('SET','d3:'..i,i) end return 1\" 0")


def wait_ready():
    for _ in range(90):
        ok = all([
            "accepting" in sh("pg16", "pg_isready -U postgres"),
            "accepting" in sh("pg17", "pg_isready -U postgres"),
            "alive" in sh("mysql", "mysqladmin ping -uroot -p\"$MYSQL_ROOT_PASSWORD\" 2>/dev/null"),
            "alive" in sh("mariadb", "mariadb-admin ping -uroot -pmariapw 2>/dev/null"),
            "1" in sh("mongo", "mongosh -u root -p 'mongo pw!' --quiet --eval 'db.runCommand({ping:1}).ok'"),
            "ListBucketResult" in s3get("/backups?list-type=2"),
            "PONG" in sh("redis", f"{R} ping"),
            "PONG" in sh("valkey", f"{V} ping"),
        ])
        if ok:
            return
        time.sleep(2)
    sys.exit("databases did not become ready")


def wait_run(run_id, timeout=240):
    t = time.time()
    while time.time() - t < timeout:
        _, r = req("GET", f"/runs/{run_id}")
        if r["status"] != "running":
            return r
        time.sleep(1.5)
    raise RuntimeError(f"run {run_id} timed out")


def main():
    print("== waiting for databases")
    wait_ready()
    print("== seeding data")
    sh("pg16", "psql -U postgres -d shop -c \"drop table if exists items; create table items(id serial primary key, name text, price numeric); insert into items(name,price) select 'item '||g, g*1.5 from generate_series(1,5000) g;\"")
    sh("pg17", "psql -U postgres -d shop -c \"create table orders(id serial primary key, total int); insert into orders(total) select g from generate_series(1,3000) g;\"")
    sh("mysql", "mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\" shop -e \"create table items(id int primary key auto_increment, name varchar(50)); insert into items(name) values ('a'),('b'),('c'),('d');\"")
    sh("mariadb", "mariadb -uroot -pmariapw shop -e \"create table t(id int primary key); insert into t values (1),(2),(3);\"")
    sh("mongo", "mongosh -u root -p 'mongo pw!' --quiet --eval 'db.getSiblingDB(\"shop\").products.insertMany([...Array(500).keys()].map(i=>({i, name:\"p\"+i})))'")
    redis_seed(("redis", R), 2000)
    redis_seed(("valkey", V), 1000)

    print("== auth & security")
    s, _ = req("GET", "/plans")
    check("unauthenticated request rejected", s == 401, s)
    s, _ = req("POST", "/auth/login", {"username": "admin", "password": "wrong"})
    check("wrong password rejected", s == 401, s)
    s, _ = req("POST", "/auth/login", {"username": "admin", "password": "InitialPass-123"}, csrf=False)
    check("login without CSRF header rejected", s == 403, s)
    s, r = req("POST", "/auth/login", {"username": "admin", "password": "InitialPass-123"})
    check("login ok + must change password", s == 200 and r["must_change_password"], r)
    cookie = next(c for c in jar if c.name == "bp_session")
    check("session cookie is HttpOnly", cookie.has_nonstandard_attr("HttpOnly"), cookie)
    s, _ = req("GET", "/plans")
    check("API blocked until password changed", s == 403, s)
    s, r = req("POST", "/auth/password", {"current_password": "InitialPass-123", "new_password": "short"})
    check("weak password rejected", s == 400, r)
    s, r = req("POST", "/auth/password", {"current_password": "InitialPass-123", "new_password": NEWPW})
    check("password changed", s == 200, r)
    s, r = req("GET", "/plans")
    check("API available after change", s == 200, r)
    s, r = req("GET", "/system")
    tools = r.get("tools", {}) if isinstance(r, dict) else {}
    check("bundled pg_dump 14-18 + mariadb-dump + mongodump", all(f"pg_dump {v}" in tools for v in (14, 15, 16, 17, 18)) and "mongodump" in tools and "mariadb-dump" in tools, tools)

    print("== sources")
    srcs = {}
    defs = [
        ("pg16", "postgres", {"mode": "fields", "host": "pg16", "port": 5432, "username": "postgres", "database": "shop"}, {"password": "pg-p@ss:w/rd"}),
        ("pg17", "postgres", {"mode": "url"}, {"url": "postgres://postgres:secret17@pg17:5432/shop?sslmode=disable"}),
        ("mysql", "mysql", {"mode": "fields", "host": "mysql", "port": 3306, "username": "root", "database": "shop"}, {"password": "my\"sql pw"}),
        ("mariadb", "mariadb", {"mode": "url"}, {"url": "mariadb://root:mariapw@mariadb:3306/shop"}),
        ("mongo", "mongodb", {"mode": "url", "database": "shop"}, {"url": "mongodb://root:mongo%20pw%21@mongo:27017/?authSource=admin"}),
        ("redis", "redis", {"mode": "fields", "host": "redis", "port": 6379}, {"password": "redis pw"}),
        ("valkey", "redis", {"mode": "url"}, {"url": "redis://backup:bk-pw@valkey:6379"}),
    ]
    for name, eng, cfg, sec in defs:
        s, r = req("POST", "/sources/test", {"name": name, "engine": eng, "config": cfg, "secrets": sec})
        check(f"test connection {name} ({r.get('server_version') if isinstance(r, dict) else ''})", s == 200 and r.get("ok"), r)
        s, r = req("POST", "/sources", {"name": name, "engine": eng, "config": cfg, "secrets": sec})
        check(f"create source {name}", s == 200, r)
        srcs[name] = r["id"]
    s, r = req("GET", f"/sources/{srcs['pg17']}")
    check("URL password is redacted in API", "secret17" not in json.dumps(r) and "••••" in r.get("url_redacted", ""), r)
    s, r = req("POST", "/sources/test", {"name": "x", "engine": "postgres", "config": {"mode": "fields", "host": "localhost", "port": 5432, "username": "postgres", "database": "shop"}, "secrets": {"password": "x"}})
    check("localhost gives Docker networking hint", not r["ok"] and any("host.docker.internal" in h for h in r.get("hints", [])), r)
    s, r = req("POST", "/sources/test", {"name": "x", "engine": "postgres", "config": {"mode": "fields", "host": "pg16", "port": 5432, "username": "postgres", "database": "shop"}, "secrets": {"password": "bad"}})
    check("bad password gives credential hint", not r["ok"] and r.get("hints"), r)

    print("== destinations")
    s, r = req("POST", "/destinations/test", {"name": "x", "type": "local", "config": {"path": "/etc/evil", "lifecycle": {"enabled": False, "transitions": [], "expire_days": 0}}})
    check("local path outside /backups rejected", not r["ok"] and "/backups" in r.get("error", ""), r)
    s, r = req("POST", "/destinations", {"name": "local", "type": "local", "config": {"path": "/backups/e2e", "lifecycle": {"enabled": False, "transitions": [], "expire_days": 0}}, "secrets": {}})
    check("create local destination", s == 200, r)
    local = r["destination"]["id"]
    s3cfg = {"bucket": "backups", "region": "us-east-1", "endpoint": "http://s3:9000", "force_path_style": True, "prefix": "bp/", "storage_class": "STANDARD",
             "lifecycle": {"enabled": True, "transitions": [], "expire_days": 400}}
    s3sec = {"access_key_id": "testkey", "secret_access_key": "testsecret"}
    s, r = req("POST", "/destinations/test", {"name": "s3", "type": "s3", "config": s3cfg, "secrets": s3sec})
    check("test S3 access", r.get("ok"), r)
    s, r = req("POST", "/destinations", {"name": "s3", "type": "s3", "config": s3cfg, "secrets": s3sec})
    check("create S3 destination + lifecycle rule applied", s == 200 and "lifecycle_message" in r, r)
    s3 = r["destination"]["id"]
    lc = s3get("/backups?lifecycle")[:600]
    check("lifecycle rule present in bucket", "backuppilot:bp" in lc, lc)
    s, r = req("POST", "/destinations", {"name": "broken", "type": "s3", "config": {**s3cfg, "bucket": "does-not-exist", "lifecycle": {"enabled": False, "transitions": [], "expire_days": 0}}, "secrets": s3sec})
    broken = r["destination"]["id"]

    print("== plans & backups")
    ret2 = {"keep_last": 2, "keep_days": 0, "keep_daily": 0, "keep_weekly": 0, "keep_monthly": 0, "keep_yearly": 0}
    plans = {}
    pdefs = [
        ("pg16-enc", "pg16", [local, s3], "zstd", True),
        ("pg17", "pg17", [s3], "zstd", False),
        ("mysql", "mysql", [local], "gzip", False),
        ("mariadb", "mariadb", [local], "zstd", False),
        ("mongo", "mongo", [local, s3], "zstd", False),
        ("partial", "mariadb", [local, broken], "zstd", False),
        ("redis", "redis", [local, s3], "zstd", True),
        ("valkey", "valkey", [s3], "gzip", False),
    ]
    for name, src, dests, comp, enc in pdefs:
        body = {"name": name, "source_id": srcs[src], "destination_ids": dests, "enabled": True, "schedule_preset": "daily", "cron_expr": "0 3 * * *",
                "compression": comp, "encrypt": enc, "passphrase": "correct horse battery staple" if enc else "", "retention": ret2, "timeout_minutes": 10}
        s, r = req("POST", "/plans", body)
        check(f"create plan {name}", s == 200 and r.get("next_run"), r)
        plans[name] = r["id"]

    runs = {}
    for name, pid in plans.items():
        s, r = req("POST", f"/plans/{pid}/run")
        runs[name] = r["run_id"]
    s, r = req("POST", f"/plans/{plans['pg17']}/run")
    check("concurrent run of same plan refused", s == 409, (s, r))
    results = {n: wait_run(rid) for n, rid in runs.items()}
    for name in ["pg16-enc", "pg17", "mysql", "mariadb", "mongo", "redis", "valkey"]:
        r = results[name]
        check(f"backup {name}: {r['status']} {r['size_bytes']}B via {r['client_tool'][:40]}", r["status"] == "success", r.get("error") or r.get("log", "")[-800:])
    check("redis/valkey versions detected", results["redis"]["server_version"].startswith("Redis 7.4") and results["valkey"]["server_version"].startswith("Valkey 8"),
          (results["redis"]["server_version"], results["valkey"]["server_version"]))
    check("redis log counts keys per database", "db0: 2006 keys" in results["redis"]["log"] and "db3: 50 keys" in results["redis"]["log"], results["redis"]["log"][-500:])
    check("pg16 server used pg_dump 16, pg17 used pg_dump 17",
          "16." in results["pg16-enc"]["client_tool"] and "17." in results["pg17"]["client_tool"], (results["pg16-enc"]["client_tool"], results["pg17"]["client_tool"]))
    pr = results["partial"]
    check("one failing destination => partial status, other copy stored", pr["status"] == "partial" and any(a["status"] == "stored" for a in pr["artifacts"]), pr)

    print("== integrity")
    r = results["pg17"]
    art = next(a for a in r["artifacts"] if a["status"] == "stored")
    s, blob = req("GET", f"/artifacts/{art['id']}/download", raw=True)
    check("download matches recorded SHA-256", s == 200 and hashlib.sha256(blob).hexdigest() == r["sha256"], (s, len(blob)))
    man = s3get(f"/backups/bp/{r['filename']}.manifest.json")
    check("manifest sidecar uploaded", r["sha256"] in man, man[:300])
    enc = results["pg16-enc"]
    ls = sh("backuppilot", f"ls -la /backups/e2e/{enc['filename'].rsplit('/',1)[0]}")
    check("encrypted file stored locally (.enc)", ".dump.zst.enc" in ls, ls)
    dec = sh("backuppilot", f"BP_PASSPHRASE='correct horse battery staple' backuppilot decrypt -in /backups/e2e/{enc['filename']} | zstd -d 2>/dev/null | head -c 5 | od -c | head -1; "
             f"BP_PASSPHRASE='correct horse battery staple' backuppilot decrypt -in /backups/e2e/{enc['filename']} | wc -c")
    check("offline decrypt CLI works (PGDMP header)", "P   G   D   M   P" in dec or int(dec.split()[-1]) > 1000, dec)
    raw = sh("backuppilot", f"head -c 6 /backups/e2e/{enc['filename']}")
    check("encrypted file has no plaintext", raw.startswith("BPENC1"), raw)

    print("== retention (keep_last=2)")
    for _ in range(2):
        time.sleep(1.1)
        s, r = req("POST", f"/plans/{plans['pg17']}/run")
        wait_run(r["run_id"])
    s, arts = req("GET", f"/artifacts?plan_id={plans['pg17']}")
    check("only 2 stored backups remain", len(arts) == 2, [a["object_key"] for a in arts])
    objs = [k for k in s3keys("bp/pg17/") if "manifest" not in k]
    check("old object really deleted from S3", len(objs) == 2, objs)

    print("== restore")
    sh("pg16", "psql -U postgres -d shop -c 'delete from items where id > 100'")
    art = next(a for a in results["pg16-enc"]["artifacts"] if a["destination_name"] == "s3")
    s, r = req("POST", f"/artifacts/{art['id']}/restore", {"target_source_id": srcs["pg16"], "target_database": "", "passphrase": "", "confirm": "wrong"})
    check("restore requires typed confirmation", s == 400, r)
    s, r = req("POST", f"/artifacts/{art['id']}/restore", {"target_source_id": srcs["pg16"], "target_database": "", "passphrase": "", "confirm": "pg16"})
    rr = wait_run(r["run_id"])
    cnt = sh("pg16", "psql -U postgres -d shop -tAc 'select count(*) from items'")
    check(f"postgres encrypted restore from S3 ({rr['status']}, rows={cnt})", rr["status"] == "success" and cnt == "5000", rr.get("log", "")[-800:])

    sh("mysql", "mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\" shop -e 'delete from items'")
    art = results["mysql"]["artifacts"][0]
    s, r = req("POST", f"/artifacts/{art['id']}/restore", {"target_source_id": srcs["mysql"], "target_database": "", "passphrase": "", "confirm": "mysql"})
    rr = wait_run(r["run_id"])
    cnt = sh("mysql", "mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\" -N shop -e 'select count(*) from items' 2>/dev/null")
    check(f"mysql restore ({rr['status']}, rows={cnt})", rr["status"] == "success" and cnt == "4", rr.get("log", "")[-800:])

    sh("mongo", "mongosh -u root -p 'mongo pw!' --quiet --eval 'db.getSiblingDB(\"shop\").products.deleteMany({i:{$gt:10}})'")
    art = next(a for a in results["mongo"]["artifacts"] if a["destination_name"] == "local")
    s, r = req("POST", f"/artifacts/{art['id']}/restore", {"target_source_id": srcs["mongo"], "target_database": "", "passphrase": "", "confirm": "mongo"})
    rr = wait_run(r["run_id"])
    cnt = sh("mongo", "mongosh -u root -p 'mongo pw!' --quiet --eval 'db.getSiblingDB(\"shop\").products.countDocuments()'")
    check(f"mongodb restore ({rr['status']}, docs={cnt})", rr["status"] == "success" and cnt == "500", rr.get("log", "")[-800:])

    print("== one-click restore")
    rid = results["pg16-enc"]["id"]
    s, q = req("GET", f"/runs/{rid}/quick-restore")
    check("quick restore targets the plan's source, prefers local copy", s == 200 and q["source_name"] == "pg16" and q["destination_name"] == "local" and q["encrypted"], q)
    s, r = req("POST", f"/runs/{rid}/quick-restore", {"source_id": srcs["mysql"]})
    check("quick restore rejects a stale target", s == 400, r)
    s, r = req("GET", f"/runs/{rr['id']}/quick-restore")
    check("restore runs cannot be quick-restored", s == 400, r)
    sh("pg16", "psql -U postgres -d shop -c 'delete from items where id > 10'")
    s, r = req("POST", f"/runs/{rid}/quick-restore", {"source_id": q["source_id"]})
    rr = wait_run(r["run_id"])
    cnt = sh("pg16", "psql -U postgres -d shop -tAc 'select count(*) from items'")
    check(f"one-click encrypted postgres restore ({rr['status']}, rows={cnt})", rr["status"] == "success" and cnt == "5000", rr.get("log", "")[-800:])

    print("== redis / valkey restore")
    sh("redis", f"{R} FLUSHALL")
    s, q = req("GET", f"/runs/{results['redis']['id']}/quick-restore")
    s, r = req("POST", f"/runs/{results['redis']['id']}/quick-restore", {"source_id": q["source_id"]})
    rr = wait_run(r["run_id"])
    got = [sh("redis", f"{R} {c}") for c in ("DBSIZE", "-n 3 DBSIZE", "HGET h b", "LRANGE l 0 -1", "ZSCORE z two", "XLEN st", "TTL ttl", "GET k:1999")]
    check(f"one-click encrypted redis restore ({rr['status']}, {got[:2]})",
          rr["status"] == "success" and got[0] == "2006" and got[1] == "50" and got[2] == "2" and got[3].split() == ["x", "y", "z"] and got[4] == "2" and got[5] == "1"
          and 80000 < int(got[6] or 0) <= 86400 and got[7] == "1999", (got, rr.get("log", "")[-500:]))
    sh("valkey", f"{V} FLUSHALL")
    art = results["valkey"]["artifacts"][0]
    s, r = req("POST", f"/artifacts/{art['id']}/restore", {"target_source_id": srcs["valkey"], "target_database": "5", "passphrase": "", "confirm": "valkey"})
    rr = wait_run(r["run_id"])
    got = [sh("valkey", f"{V} {c}") for c in ("DBSIZE", "-n 5 DBSIZE")]
    check(f"valkey ACL-user restore from S3 into db 5 ({rr['status']}, {got})", rr["status"] == "success" and got == ["0", "1056"], rr.get("log", "")[-500:])
    enc = results["redis"]
    off = sh("backuppilot", f"BP_PASSPHRASE='correct horse battery staple' BP_REDIS_URL='redis://:redis%20pw@redis:6379' "
                           f"backuppilot redis-restore -db 9 -in /backups/e2e/{enc['filename']} 2>&1")
    got = sh("redis", f"{R} -n 9 DBSIZE")
    check(f"offline redis-restore CLI ({got})", got == "2056" and "restored 2056 keys" in off, off[-300:])
    s, r = req("POST", "/sources/test", {"name": "x", "engine": "redis", "config": {"mode": "fields", "host": "redis", "port": 6379}, "secrets": {"password": "wrong"}})
    check("redis wrong password gives credential hint", not r["ok"] and any("Redis rejected" in h for h in r.get("hints", [])), r)

    print("== config export / import")
    s, r = req("POST", "/config/export", {"include_secrets": True, "passphrase": "short"})
    check("secret export requires strong passphrase", s == 400, r)
    s, doc = req("POST", "/config/export", {"include_secrets": True, "passphrase": "export-passphrase-123"})
    check("encrypted export has no plaintext secrets", s == 200 and doc["encrypted"] and "secret17" not in json.dumps(doc) and "testsecret" not in json.dumps(doc), str(doc)[:200])
    s, plain = req("POST", "/config/export", {"include_secrets": False, "passphrase": ""})
    check("plain export without secrets", s == 200 and "secret17" not in json.dumps(plain) and len(plain["data"]["plans"]) == 8, str(plain)[:300])
    s, r = req("POST", "/config/import", {"document": doc, "passphrase": "wrong-passphrase!!", "mode": "merge"})
    check("import with wrong passphrase rejected", s == 400, r)
    s, r = req("POST", "/config/import", {"document": doc, "passphrase": "export-passphrase-123", "mode": "replace"})
    check(f"import (replace) ok: {r}", s == 200 and r["created"] >= 13, r)
    s, ps = req("GET", "/plans")
    p = next(x for x in ps if x["name"] == "pg16-enc")
    s, r = req("POST", f"/plans/{p['id']}/run")
    rr = wait_run(r["run_id"])
    check("imported encrypted plan runs successfully", rr["status"] == "success", rr.get("error"))
    s, blob = req("GET", "/config/sqlite", raw=True)
    check("SQLite snapshot download", s == 200 and blob[:15] == b"SQLite format 3", blob[:20])

    print("== cost warnings")
    s, r = req("POST", "/destinations", {"name": "cold", "type": "s3", "config": {**s3cfg, "prefix": "cold/", "storage_class": "GLACIER_IR", "lifecycle": {"enabled": False, "transitions": [], "expire_days": 0}}, "secrets": s3sec})
    cold = r["destination"]["id"]
    s, r = req("POST", "/plans", {"name": "warn", "source_id": ps[0]["source_id"], "destination_ids": [cold], "enabled": False, "schedule_preset": "daily", "cron_expr": "0 3 * * *",
                                  "compression": "zstd", "encrypt": False, "passphrase": "", "retention": {**ret2, "keep_last": 7}, "timeout_minutes": 10})
    check("early-deletion fee warning for GLACIER_IR + 7 daily", any("early-deletion" in w for w in r.get("warnings", [])), r.get("warnings"))

    print("== logout")
    req("POST", "/auth/logout")
    s, _ = req("GET", "/plans")
    check("logged out", s == 401, s)

    print()
    if failures:
        print(f"FAILED: {len(failures)} check(s): {failures}")
        sys.exit(1)
    print("ALL CHECKS PASSED")


if __name__ == "__main__":
    main()
