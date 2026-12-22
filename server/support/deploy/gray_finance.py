"""Finance report/export gray handoff; run locally on an authorized Linux Docker host only.

In a fresh root-owned mode-0700 directory provide plan.json (0600):
{revision, candidate_image, writer_id, writer_image, main_id, nginx_id, nginx_sha256, month,
 scope_sha256, writer_exe_dev, writer_exe_ino}. scope.json is a separately approved CI artifact.
Use full container IDs, sha256: image IDs, full revision and a closed YYYY-MM. A real complete
invoice is NOT required. After independent CI/artifact approval run prepare, then activate --confirm SHA.
verify returns fresh E-facing identity evidence bound to prepared.json. Rollback --confirm SHA
only restores read routing. Other sidecars, token attestation and CI remain independent gates.
Use the same --state directory for all actions. Keep it and its private SQLite backups.
No production user session is required or used. Authenticated numbers are from isolated shadows
with a synthetic main source; these are not a verification of the live customer ledger.
On production only local process identity, protected mounts, actual proxy upstream and anonymous
denial are verified. After dedicated-token use, keep the corrected finance reader on bot rollback.
"""
import argparse
from contextlib import contextmanager
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import time

import gray_paths
import release
from gray_finance_cases import (ACTOR, check_cases, fingerprint, history_digest, history_ids, invoice_copy, need,
                                safe_for_legacy_reader, seed, snapshot, synthetic_source)


HEX = r"[0-9a-f]{64}"
IMAGE = "sha256:"+HEX
NAME = r"ztapi-finance(?:-[a-z0-9]+)*"
ADMIN = "admin.ztapi.vip"
PREFIX = "/api/admin/finance-reporting/"
DB = {"/data":"finance.db", "/support":"support.db", "/telegram-support":"support.db"}
RO_STORE = "file:/data/finance.db?mode=ro&_pragma=query_only(1)"
STATE_VERSION = 1
WITNESS_HEADER = b"X-ZTAPI-Gray-Read-Probe"
CONF_DIR = Path("/opt/ztapi/production-runtime/nginx/conf.d")
NGINX_DIR = "/etc/nginx/conf.d"
CONF_FILE = "default.conf"
LEGACY_REV = "37b8091993a140209dc272b1e40b95082670d00c"
LEGACY_IMAGE = "sha256:1a0c4493e8558384be7fb34f07a4a190493e19eddcc7e3512a5ef1bf6c959bfc"
LEGACY_FILE = Path("/opt/ztapi/releases/xcloud-962ba09-finance-37b8091-prepared/ztapi-finance-37b8091-linux-amd64")
LEGACY_SHA = "3a34483d9cddc1a831a2506f1d24f9651d47f49dce49cdcf79c5b013552f454e"
LEGACY_SIZE = 36964995
# Published baseline identity and the exact reviewed overlay. No build tools or
# source checkout are loaded on the host; the release revision comes from CI.
PUBLIC_BASE = "a2a340f2802c62376d89d73c5e20427e87e43091"
BASE_TREE = "6fd8f2fd4638a03641d77e437fb8dffd7259fa38"
BASE_MANIFEST = "86e6a6713133898f1180014694a007f3d795e670395b4c78c0e21ba439e504db"
SCOPE_PATHS = {"server/finance/support_usage.go","server/finance/support_usage_test.go",
               "server/support/provider.go","server/support/provider_types.go","server/support/provider_haiku.go",
               "server/support/provider_haiku_test.go","server/support/provider_haiku_reader_test.go"}


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def encoded(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()


def history_stream(report):
    rows=report["customer_service_costs"]
    # No customer names, conversation content, amounts or real call IDs leave
    # the protected host. Digest the entire canonical report AND individual rows.
    return b"".join(encoded(v)+b"\n" for v in [
        {"month_report_sha256":history_digest(report)},
        *({"row_sha256":fingerprint(r)} for r in rows),
    ])


def file_digest(path):
    h=hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda:f.read(1024**2),b""):
            h.update(chunk)
    return h.hexdigest()


def snapshot_hash(paths):
    return fingerprint({dst:file_digest(Path(val[0])/DB.get(dst,"source.db")) for dst,val in paths.items()})




def parse(raw):
    def unique(pairs):
        obj = dict(pairs)
        need(len(obj)==len(pairs), "duplicate_json_key")
        return obj
    return json.loads(raw, object_pairs_hook=unique)


def pinned(plan):
    keys = {"revision","candidate_image","writer_id","writer_image","main_id","nginx_id","nginx_sha256","month","scope_sha256"}
    inode={"writer_exe_dev","writer_exe_ino"}
    need(set(plan)==keys|inode and all(isinstance(plan[k],str) for k in keys) and
         all(type(plan[k]) is int and plan[k]>0 for k in inode), "plan_fields")
    for k in ("writer_id","main_id","nginx_id","nginx_sha256","scope_sha256"):
        need(re.fullmatch(HEX,plan[k]), "plan_id")
    need(len({plan[k] for k in ("writer_id","main_id","nginx_id")})==3 and
         re.fullmatch(IMAGE,plan["candidate_image"]) and re.fullmatch(IMAGE,plan["writer_image"])
         and plan["writer_image"]==LEGACY_IMAGE and plan["candidate_image"]!=LEGACY_IMAGE and
         dedicated_revision(plan["revision"])
         and re.fullmatch(r"20\d\d-(0[1-9]|1[0-2])",plan["month"]), "plan_pins")


def dedicated_revision(value):
    return (isinstance(value,str) and re.fullmatch("[0-9a-f]{40}",value) and
            value!=LEGACY_REV and not value.startswith("8b511665"))


def check_scope(d,p,source):
    # Trust anchor: SHA of this entire document from independent release approval,
    # not a claim obtained from the running image or generated by make_plan.
    keys={"schema","revision","image_id","exe_sha256","source_json_sha256","server_sha256",
          "ci_run_ids","private_ci","public_ci"}
    need(isinstance(d,dict) and set(d)==keys and d["schema"]=="finance-support-reader-v1" and
         d["image_id"]==p["candidate_image"]!=LEGACY_IMAGE and d["revision"]==p["revision"] and
         dedicated_revision(d["revision"]), "unapproved_finance_lineage")
    need(set(source)=={"public_commit","baseline_revision","baseline_server_tree","public_manifest_sha256",
                       "changed_paths","server_sha256","baseline_remainder_sha256","candidate_remainder_sha256"} and
         source["public_commit"]==PUBLIC_BASE and source["baseline_revision"]==LEGACY_REV and
         source["baseline_server_tree"]==BASE_TREE and source["public_manifest_sha256"]==BASE_MANIFEST and
         source["changed_paths"]==sorted(SCOPE_PATHS),"finance_source_scope")
    need(all(isinstance(d[k],str) and re.fullmatch(HEX,d[k]) for k in ("exe_sha256","server_sha256","source_json_sha256"))
         and d["exe_sha256"]!=LEGACY_SHA and d["server_sha256"]==source["server_sha256"] and
         re.fullmatch(HEX,source["baseline_remainder_sha256"]) and
         source["baseline_remainder_sha256"]==source["candidate_remainder_sha256"],"finance_build_evidence")
    ci=[d["private_ci"],d["public_ci"]]
    need(all(set(c)=={"repository","head_sha","workflow_id","run_id","run_sha256","jobs_sha256"} and
             re.fullmatch(r"[\w.-]+/[\w.-]+",c["repository"]) and re.fullmatch("[0-9a-f]{40}",c["head_sha"]) and
             all(type(c[k]) is int and c[k]>0 for k in ("run_id","workflow_id")) and
             all(re.fullmatch(HEX,c[k]) for k in ("run_sha256","jobs_sha256")) for c in ci) and
         d["ci_run_ids"]==[c["run_id"] for c in ci] and ci[0]["run_id"]!=ci[1]["run_id"] and
         ci[0]["head_sha"]==d["revision"]!=ci[1]["head_sha"] and ci[0]["repository"]!=ci[1]["repository"] and
         ci[1]["repository"]=="Mandked4bz/ztapi-source","finance_ci_binding")


def check_ci(run,jobs,c):
    expected={"media-commercial-gates","commercial-finance","financial-integrity","usdt-settled-replay","health-integrity"}
    need(run["id"]==c["run_id"] and run["workflow_id"]==c["workflow_id"] and run["head_sha"]==c["head_sha"] and
         run["repository"]["full_name"]==c["repository"] and type(run["repository"]["id"]) is int and
         run["repository"]["id"]>0 and run["path"]==".github/workflows/ztapi-financial-ci.yml" and
         run["status"]=="completed" and run["conclusion"]=="success","finance_ci_run")
    rows=jobs["jobs"]
    need(len(rows)==jobs["total_count"]==len(expected) and {r["name"] for r in rows}==expected and
         len({r["id"] for r in rows})==len(rows) and all(type(r["id"]) is int and r["id"]>0 and
         r["head_sha"]==c["head_sha"] and r["run_id"]==c["run_id"] and r["status"]=="completed" and
         r["conclusion"]=="success" for r in rows),"finance_ci_jobs")
    return run["repository"]["id"]


def read_scope(path,plan):
    raw=private_bytes(path)
    need(digest(raw)==plan["scope_sha256"],"finance_scope_digest")
    data=parse(raw)
    def evidence(name,expected,limit=128*1024):
        raw=private_bytes(path.parent/name,limit)
        need(digest(raw)==expected,"finance_evidence_digest")
        return parse(raw)
    source=evidence("source.json",data["source_json_sha256"])
    check_scope(data,plan,source)
    repos=[]
    for kind in ("private","public"):
        c=data[kind+"_ci"]
        repos.append(check_ci(evidence(kind+"-ci.json",c["run_sha256"],1024**2),
                              evidence(kind+"-ci-jobs.json",c["jobs_sha256"],8*1024**2),c))
    need(repos[0]!=repos[1],"finance_ci_repositories")
    return data


def snippet(name):
    need(re.fullmatch(NAME,name), "upstream_name")
    return "".join(f"        if ($uri = {PREFIX}{kind}) {{ set $ztapi_finance http://{name}:3011; }}\n"
                   for kind in ("report","export")).encode()


def witness_text(witness):
    ip,nonce=witness
    need(str(ipaddress.IPv4Address(ip))==ip and re.fullmatch("[0-9a-f]{32}",nonce),"probe_binding")
    # Never disclose an internal address. Only echo an opaque caller-supplied
    # challenge when the actual response came from the exact expected IP:port.
    mapping=(f'map "$http_x_ztapi_gray_read_probe|$upstream_addr" $gray_finance_proof {{\n'
             f'    default "";\n    ~^{nonce}[|]{ip.replace(".", "[.]")}:3011\\z "{nonce}";\n}}\n').encode()
    header=b"    add_header "+WITNESS_HEADER+b" $gray_finance_proof always;\n"
    return mapping,header


def render(raw, old, new, witness=None):
    need(re.fullmatch(NAME,old) and old!=new and b"\r" not in raw, "route_input")
    anchor = f"        set $ztapi_finance http://{old}:3011;\n".encode()
    prefix = b"    location ^~ /api/admin/finance-reporting/ {\n"
    need(raw.count(prefix)==1 and raw.count(b"/api/admin/finance-reporting/")==1 and
         raw.count(anchor)==1 and raw.count(b"set $ztapi_finance ")==1, "ambiguous_route")
    start = raw.index(prefix)
    server = raw.rfind(b"server {\n",0,start)
    head = raw[server:start]
    need(server>=0 and b"\n}\n" not in head and re.findall(rb"(?m)^\s*server_name (.*);$",head)
         ==[b"admin.ztapi.vip"], "non_admin_route")
    end = raw.find(b"\n    }", start)
    block = raw[start+len(prefix):end]+b"\n"
    need(end>start and anchor in block and block.count(b"        proxy_pass $ztapi_finance;\n")==1
         and block.index(anchor)<block.index(b"proxy_pass") and
         all(re.fullmatch(rb"        (?:resolver|set|proxy_pass|proxy_http_version|proxy_set_header|proxy_read_timeout|client_max_body_size) [^{};\n]+;",l)
             for l in block.splitlines()), "unsupported_route_shape")
    result=raw.replace(anchor,anchor+snippet(new),1)
    if witness:
        mapping,header=witness_text(witness)
        admin=b"    server_name admin.ztapi.vip;\n"
        # Add at the same level as the site's existing headers, never shadow
        # inherited security headers at the location/if level.
        stop=raw.find(b"\n}",start)
        need(raw.count(admin)==1 and stop>=0 and re.search(rb"(?m)^    add_header ",raw[server:stop])
             and b"$gray_finance_proof" not in raw and WITNESS_HEADER.lower() not in raw.lower(),
             "unsupported_admin_header_inheritance")
        result=mapping+result.replace(admin,admin+header,1)
    return result


def restore(raw, old, new, witness=None):
    marker = snippet(new)
    need(raw.count(marker)==1, "unowned_gray_route")
    clean = raw.replace(marker,b"",1)
    if witness:
        mapping,header=witness_text(witness)
        need(clean.count(mapping)==clean.count(header)==1,"gray_probe_modified")
        clean=clean.replace(mapping,b"",1).replace(header,b"",1)
    need(render(clean,old,new,witness)==raw, "gray_route_modified")
    return clean


def transition(host, forward):
    host.check(forward)
    original = host.config()
    if forward:
        need(digest(original)==host.p["nginx_sha256"],"activation_baseline_drift")
        changed = render(original,host.old,host.new,host.witness)
        host.routed(host.old)
        host.compare_live()
    else:
        host.can_restore()
        # Recover even if the process died after atomic rename but before reload.
        if snippet(host.new) not in original:
            render(original,host.old,host.new)
            host.reload()
            host.routed(host.old)
            return
        changed = restore(original,host.old,host.new,host.witness)
    host.check(forward)
    installed=False
    try:
        host.replace(original,changed)
        installed=True
        host.reload()
        if forward:
            return host.verify()
        host.routed(host.old)
    except Exception:
        # Never clobber an operator's intervening modification in either direction.
        if not installed and not host.owns_config(changed):
            raise
        need(host.owns_config(changed),"config_drift_manual_recovery")
        if forward:
            host.can_restore()
        else:
            host.check(True)
        host.replace(changed,original)
        host.reload()
        host.routed(host.old if forward else host.new)
        raise


def command(args, data=b"", timeout=35):
    proc = subprocess.run(args,input=data,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,
                          timeout=timeout,env={"PATH":"/usr/bin:/bin","HOME":"/nonexistent",
                                               "DOCKER_CONFIG":"/nonexistent"})
    need(proc.returncode==0, "local_command_failed")
    return proc.stdout


def docker(*args,data=b"",timeout=35):
    return command(["/usr/bin/docker","--host=unix:///var/run/docker.sock",*args],data,timeout)


def obj(kind, ident):
    items=parse(docker(kind,"inspect",ident))
    need(len(items)==1 and items[0]["Id"]==ident,"docker_identity")
    return items[0]


def identity(o):
    need(o["State"]["Status"]=="running" and not o["State"]["Restarting"] and not o["State"]["Paused"],
         "container_not_running")
    return dict(container_id=o["Id"],image_id=o["Image"],started_at=o["State"]["StartedAt"])


def private_ip(o):
    ip = ipaddress.IPv4Address(o["NetworkSettings"]["Networks"]["ztapi_app"]["IPAddress"])
    need(any(ip in ipaddress.ip_network(s) for s in ("10.0.0.0/8","192.168.0.0/16","172.16.0.0/12")),
         "nonlocal_report_endpoint")
    return str(ip)


def mounts(o, reader, shadow=False, *, legacy=False):
    entries = {m["Destination"]:m for m in o["Mounts"] if m["Type"]!="tmpfs"}
    stores={**DB,"/synthetic":"source.db"} if shadow else DB
    expected=set(stores)|({"/candidate"} if legacy else set())
    need(set(entries)==expected and all(sum(m["Destination"]==dst for m in o["Mounts"])==1
                                       for dst in expected),"finance_mounts")
    result = {}
    for dst,filename in stores.items():
        m=entries[dst]
        need(m["Type"]=="bind" and m["RW"] is (not reader and dst=="/data"),"finance_mount_mode")
        pid=o["State"]["Pid"]
        need(type(pid) is int and pid>1,"mounted_db_drift")
        source=(Path(m["Source"]) if shadow else gray_paths.mount_source(m["Source"],"finance",dst,pid=pid))
        path=source/filename
        st=path.stat()
        need(path.resolve(strict=True)==path and stat.S_ISREG(st.st_mode) and
             Path("/proc",str(o["State"]["Pid"]),"root"+dst,filename).samefile(path),"mounted_db_drift")
        result[dst]=(str(path.parent),st.st_dev,st.st_ino)
    need(len({v[1:] for v in result.values()})==len(stores),"aliased_databases")
    return result


def values(o):
    pairs=[s.split("=",1) for s in o["Config"]["Env"]]
    env=dict(pairs)
    need(len(env)==len(pairs),"duplicate_env")
    return env


def executable_pin(o,expected_sha,legacy=False):
    pid=o["State"]["Pid"]
    need(type(pid) is int and pid>1 and o["Config"]["User"]=="10001:10001","finance_exe_process")
    proc=Path("/proc",str(pid))
    status=(proc/"status").read_bytes()
    for key in (b"Uid",b"Gid"):
        rows=re.findall(rb"(?m)^"+key+rb":[ \t]+([\d \t]+)$",status)
        need(len(rows)==1 and rows[0].split()==[b"10001"]*4,"finance_exe_user")
    mounted=proc/"root"/("candidate" if legacy else "ztapi-finance")
    source=LEGACY_FILE if legacy else mounted
    if legacy:
        for parent in reversed(source.parents):
            st=parent.lstat()
            need(stat.S_ISDIR(st.st_mode) and st.st_uid==st.st_gid==0 and not st.st_mode&0o022,
                 "untrusted_legacy_parent")
    with os.fdopen(os.open(source,os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK),"rb") as stream:
        st=os.fstat(stream.fileno())
        need(stat.S_ISREG(st.st_mode) and 0<st.st_size<=256*1024**2 and not st.st_mode&0o022 and
             (not legacy or (st.st_uid==st.st_gid==0 and st.st_nlink==1 and
              stat.S_IMODE(st.st_mode)==0o555 and st.st_size==LEGACY_SIZE)), "finance_exe_metadata")
        def bound():
            return all(os.path.samestat(st,p.stat()) for p in (mounted,proc/"exe",source))
        need(bound(),"finance_exe_inode")
        h=hashlib.sha256()
        for part in iter(lambda:stream.read(1024**2),b""): h.update(part)
        need(h.hexdigest()==expected_sha and os.fstat(stream.fileno()).st_ctime_ns==st.st_ctime_ns and
             bound(),"finance_exe_changed")
    return dict(sha256=expected_sha,dev=st.st_dev,ino=st.st_ino,size=st.st_size)


def legacy_executable(o,shadow=False):
    need(o["Image"]==LEGACY_IMAGE and o["Path"]=="/candidate" and not o["Args"],"legacy_process")
    expected={*DB,"/candidate"}|({"/synthetic"} if shadow else set())
    binds=[m for m in o["Mounts"] if m["Type"]!="tmpfs"]
    need(len(binds)==len(expected) and {m["Destination"] for m in binds}==expected and
         all(m["Type"]=="bind" for m in binds) and
         not any(m["Type"]=="tmpfs" and m["Destination"]!="/tmp" for m in o["Mounts"]),"legacy_mount_set")
    m=next(m for m in binds if m["Destination"]=="/candidate")
    need(m["RW"] is False and m["Source"]==str(LEGACY_FILE),"legacy_exe_bind")
    return executable_pin(o,LEGACY_SHA,True)


def legacy_image_contract(cfg):
    keys=[s.partition("=")[0] for s in (cfg.get("Env") or [])]
    need(cfg["Entrypoint"]==["/usr/local/bin/ztapi-finance"] and cfg["User"]=="ztapi" and
         sorted(keys)==["GIN_MODE","PATH","PORT"] and not cfg.get("Volumes"),"legacy_base_image")


def reader_env(writer, revision):
    # Only the live finance *service* needs its existing DSN and verification
    # key. Do not propagate any incidental operator or third-party credentials.
    allowed={"PATH","TZ","GOMEMLIMIT","GOMAXPROCS","FINANCE_READ_DRIVER","FINANCE_READ_DSN",
             "FINANCE_STORE","FINANCE_LISTEN","FINANCE_ADMIN_ORIGIN","FINANCE_SUPPORT_STORE",
             "FINANCE_TELEGRAM_SUPPORT_STORE","FINANCE_REPORT_ONLY","ZTAPI_SESSION_SIGNING_KEY"}
    env = {k:writer[k] for k in allowed if k in writer}
    need(env["FINANCE_STORE"]=="/data/finance.db" and env["FINANCE_READ_DRIVER"]=="mysql" and
         env["FINANCE_LISTEN"]==":3011" and env["FINANCE_ADMIN_ORIGIN"]=="https://"+ADMIN and
         env["FINANCE_SUPPORT_STORE"]=="/support/support.db" and
         env["FINANCE_TELEGRAM_SUPPORT_STORE"]=="/telegram-support/support.db" and
         env.get("FINANCE_REPORT_ONLY","false")!="true", "unknown_writer_contract")
    need(env.get("FINANCE_READ_DSN") and env.get("ZTAPI_SESSION_SIGNING_KEY"),"missing_service_settings")
    env.update(FINANCE_STORE=RO_STORE,FINANCE_REPORT_ONLY="true",FINANCE_SOURCE_COMMIT=revision)
    need(all(re.fullmatch("[A-Za-z_][A-Za-z0-9_]*",k) and not any(c in v for c in "\r\n\x00")
             for k,v in env.items()),"unsafe_env")
    return env


def private_bytes(path,limit=128*1024):
    with os.fdopen(os.open(path,os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK),"rb") as stream:
        st=os.fstat(stream.fileno())
        need(stat.S_ISREG(st.st_mode) and st.st_nlink==1 and st.st_uid==0 and
             not st.st_mode & 0o077 and st.st_size<=limit,"unprotected_state")
        raw=stream.read(limit+1)
        need(len(raw)==st.st_size,"unprotected_state")
        return raw


def diskjson(path):
    return parse(private_bytes(path))


class Shadow:
    """A capability created only from fresh randomness, never from writer configuration."""
    def __init__(self, revision):
        self.env=dict(FINANCE_READ_DRIVER="sqlite",
                      FINANCE_READ_DSN="file:/synthetic/source.db?mode=ro&_pragma=query_only(1)",
                      FINANCE_STORE=RO_STORE,FINANCE_REPORT_ONLY="true",FINANCE_SOURCE_COMMIT=revision,
                      FINANCE_SUPPORT_STORE="/support/support.db",
                      FINANCE_TELEGRAM_SUPPORT_STORE="/telegram-support/support.db",
                      FINANCE_ADMIN_ORIGIN="https://fixture.invalid",FINANCE_LISTEN="127.0.0.1:3011",
                      ZTAPI_SESSION_SIGNING_KEY=os.urandom(40).hex(),GOMAXPROCS="2",GOMEMLIMIT="160MiB",
                      PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")

    def report(self,o,month,closed):
        need(o["HostConfig"]["NetworkMode"]=="none" and
             set(o["NetworkSettings"]["Networks"])=={"none"} and values(o)==self.env,"shadow_only")
        pid=o["State"]["Pid"]
        need(type(pid) is int and pid>1,"shadow_pid")
        token=release.jwt(self.env["ZTAPI_SESSION_SIGNING_KEY"],ACTOR)
        headers=f'header = "Authorization: Bearer {token}"\nheader = "New-Api-User: {ACTOR}"\n'
        raw=command(["/usr/bin/nsenter","--target",str(pid),"--net","/usr/bin/curl","--disable",
                     "--silent","--fail","--noproxy","*","--connect-timeout","2","--max-time","13",
                     "--max-filesize","16777216","--config","-",
                     "http://127.0.0.1:3011"+PREFIX+"report?month="+month],headers.encode(),timeout=16)
        reply=parse(raw)
        d=reply["data"]
        need(reply.get("success") is True and d["source_commit"]==self.env["FINANCE_SOURCE_COMMIT"] and
             d["month"]==month and (not closed or d["period_closed"] is True) and d["support_source_status"]=="available"
             and d["timezone"]=="Asia/Shanghai" and d["currency"]=="USDT" and
             isinstance(d["customer_service_costs"],list),"shadow_report_identity")
        return d


def write_once(path,data):
    release.save(path,data)
    fd=os.open(path.parent,os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def conf_stamp(st):
    need(stat.S_ISREG(st.st_mode) and stat.S_IMODE(st.st_mode)==0o600 and
         st.st_nlink==1 and st.st_uid==st.st_gid==0 and st.st_size<=4*1024**2,"unsafe_nginx_file")
    return st.st_dev,st.st_ino,st.st_size,st.st_mtime_ns


def conf_read(directory,name):
    fd=os.open(name,os.O_RDONLY|os.O_NONBLOCK|os.O_NOFOLLOW,dir_fd=directory)
    with os.fdopen(fd,"rb") as stream:
        pin=conf_stamp(os.fstat(fd))
        raw=stream.read(pin[2]+1)
        need(len(raw)==pin[2] and pin==conf_stamp(os.fstat(fd))==
             conf_stamp(os.stat(name,dir_fd=directory,follow_symlinks=False)),"nginx_read_drift")
        return pin,raw


def exchange_conf(directory,temp):
    # A normal replace discards a racing writer's inode. Linux EXCHANGE preserves
    # the displaced inode at temp until we have compared it to the pinned input.
    import ctypes
    libc=ctypes.CDLL(None,use_errno=True)
    if libc.renameat2(directory,temp.encode("ascii"),directory,CONF_FILE.encode("ascii"),2)!=0:
        raise OSError(ctypes.get_errno(),"nginx_exchange_failed")


class Host:
    def __init__(self, state, plan):
        self.state,self.p = state,plan
        pinned(plan)
        self.scope=read_scope(state/"scope.json",plan)
        writer=obj("container",plan["writer_id"])
        self.old=writer["Name"].lstrip("/")
        self.new="ztapi-finance-gray-"+plan["revision"][:12]
        need(self.old==release.FINANCE_LIVE and writer["Image"]==plan["writer_image"],"writer_identity")
        legacy_image_contract(obj("image",LEGACY_IMAGE)["Config"])
        self.old_exe=legacy_executable(writer)
        need((self.old_exe["dev"],self.old_exe["ino"])==(plan["writer_exe_dev"],plan["writer_exe_ino"]),
             "legacy_exe_replaced")
        self.env=values(writer)
        self.old_rev=self.env["FINANCE_SOURCE_COMMIT"]
        need(self.old_rev==LEGACY_REV,"legacy_declared_revision")
        reader_env(self.env,plan["revision"])
        self.paths=mounts(writer,False,legacy=True)
        self.core={}
        for role,name in (("main",release.MAIN),("nginx",release.NGINX),("writer",self.old)):
            o=obj("container",plan[role+"_id"])
            need(o["Name"]=="/"+name,"unexpected_core_name")
            self.core[role]=identity(o)
        self.cid=None
        self.witness=None
        self.runs=[]

    @contextmanager
    def config_dir(self):
        o=obj("container",self.p["nginx_id"])
        pid=o["State"]["Pid"]
        need(o["Name"]=="/"+release.NGINX and identity(o)==self.core["nginx"] and
             type(pid) is int and pid>1 and release.CONF==NGINX_DIR+"/"+CONF_FILE,"nginx_identity")
        binds=[m for m in o["Mounts"] if m["Destination"]==NGINX_DIR]
        need(len(binds)==1 and binds[0]["Type"]=="bind" and binds[0]["RW"] is False and
             binds[0]["Source"]==str(CONF_DIR) and
             not any(m["Destination"]==release.CONF for m in o["Mounts"]),"nginx_readonly_bind")
        flags=os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW
        fd=os.open("/",flags)
        try:
            for part in ("",*CONF_DIR.parts[1:]):
                if part:
                    child=os.open(part,flags,dir_fd=fd)
                    os.close(fd)
                    fd=child
                st=os.fstat(fd)
                need(st.st_uid==st.st_gid==0 and not st.st_mode & 0o022,"untrusted_nginx_parent")
            visible=Path("/proc",str(pid),"root"+NGINX_DIR)
            need(os.path.samestat(os.fstat(fd),visible.stat()),"nginx_directory_inode")
            yield fd,visible/CONF_FILE
        finally:
            os.close(fd)

    @contextmanager
    def config_lock(self):
        import fcntl
        with self.config_dir() as (fd,_):
            fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)
            self._conf_dir=os.fstat(fd)
            try:
                yield
            finally:
                self._conf_dir=None

    def config(self):
        with self.config_dir() as (fd,visible):
            pin,raw=conf_read(fd,CONF_FILE)
            need(conf_stamp(visible.lstat())==pin,"nginx_file_inode")
            self._conf_seen=pin
            return raw

    def owns_config(self,data):
        return self.config()==data and self._conf_seen==getattr(self,"_installed_conf",None)

    def reload(self):
        pin=self._conf_seen
        validated=self.config()
        need(self._conf_seen==pin,"nginx_reload_drift")
        docker("exec",self.p["nginx_id"],"nginx","-t")
        need(self.config()==validated and self._conf_seen==pin,"nginx_reload_drift")
        docker("exec",self.p["nginx_id"],"nginx","-s","reload")

    def replace(self,original,changed):
        with self.config_dir() as (fd,_):
            need(self._conf_dir and os.path.samestat(self._conf_dir,os.fstat(fd)),"nginx_directory_lock")
            pinned=(self._conf_seen,original)
            def current():
                with self.config_dir() as (fresh,visible):
                    need(os.path.samestat(os.fstat(fd),os.fstat(fresh)),"nginx_directory_inode")
                    pin,data=conf_read(fd,CONF_FILE)
                    need(pin==conf_stamp(visible.lstat()),"nginx_file_inode")
                    return pin,data
            need(current()==pinned,"nginx_cas_drift")
            temp=".gray-"+os.urandom(16).hex()+".tmp"
            out=os.open(temp,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,0o600,dir_fd=fd)
            cleanup=os.fstat(out)
            try:
                with os.fdopen(out,"wb") as stream:
                    stream.write(changed)
                    stream.flush()
                    os.fsync(out)
                staged=conf_read(fd,temp)
                need(staged[1]==changed and current()==pinned,"nginx_cas_drift")
                exchange_conf(fd,temp)
                cleanup=None  # Do not unlink a displaced version without identifying it.
                try:
                    displaced=conf_read(fd,temp)
                    need(displaced==pinned and current()==staged,"nginx_exchange_drift")
                    os.fsync(fd)
                    need(self.config()==changed and self._conf_seen==staged[0],"config_swap_readback")
                except BaseException:
                    # Undo only our still-installed inode. Preserve the displaced
                    # bytes (including any external change), not a stale backup.
                    saved=conf_read(fd,temp)
                    need(current()==staged,"config_drift_manual_recovery")
                    exchange_conf(fd,temp)
                    os.fsync(fd)
                    need(current()==saved and conf_read(fd,temp)==staged,"config_drift_manual_recovery")
                    cleanup=os.stat(temp,dir_fd=fd,follow_symlinks=False)
                    raise
                old_stat=os.stat(temp,dir_fd=fd,follow_symlinks=False)
                need(conf_stamp(old_stat)==pinned[0],"nginx_displaced_drift")
                cleanup=old_stat
                self._installed_conf=staged[0]
            finally:
                if cleanup and os.path.samestat(cleanup,os.stat(temp,dir_fd=fd,follow_symlinks=False)):
                    os.unlink(temp,dir_fd=fd)
                    os.fsync(fd)

    def check(self,forward=True):
        for role,pin in self.core.items():
            need(identity(obj("container",pin["container_id"]))==pin,"core_runtime_changed")
        writer=obj("container",self.p["writer_id"])
        need(legacy_executable(writer)==self.old_exe and mounts(writer,False,legacy=True)==self.paths and
             values(writer)==self.env,"writer_binding_changed")
        if forward and self.cid:
            self.reader(self.cid,self.p["candidate_image"],self.p["revision"],self.paths,self.new)

    def reader(self,cid,image,revision,paths,name,shadow=None):
        o=obj("container",cid)
        ident=identity(o)
        old=image==LEGACY_IMAGE
        if old:
            need(shadow and revision==LEGACY_REV and legacy_executable(o,True)==self.old_exe,"legacy_shadow_exe")
        else:
            need(image==self.p["candidate_image"] and revision==self.scope["revision"] and
                 o["Config"]["Labels"].get("org.opencontainers.image.revision")==revision,"candidate_scope_identity")
            executable_pin(o,self.scope["exe_sha256"])
        need(o["Name"]=="/"+name and o["Image"]==image and o["Path"]==("/candidate" if old else "/ztapi-finance") and
             not o["Args"] and
             o["Config"]["User"]=="10001:10001" and o["HostConfig"]["ReadonlyRootfs"] and
             not o["HostConfig"]["Privileged"] and not o["HostConfig"]["PortBindings"] and
             set(o["NetworkSettings"]["Networks"])==({"none"} if shadow else {"ztapi_app","ztapi_data"}) and
             o["HostConfig"]["NetworkMode"]==("none" if shadow else "ztapi_app") and
             values(o)==(shadow.env if shadow else reader_env(self.env,revision)) and
             mounts(o,True,shadow is not None,legacy=old)==paths,"reader_contract")
        return ident

    def anonymous(self,cid,path,*,routed=False,active=False):
        ip=private_ip(obj("container",self.p["nginx_id"] if routed else cid))
        args=["/usr/bin/curl","--disable","--silent","--noproxy","*","--connect-timeout","2",
              "--max-time","5","--max-filesize","65536","--dump-header","-"]
        url="http://"+ip+":3011"
        if routed:
            url="https://"+ADMIN
            args.extend(["--resolve",ADMIN+":443:"+ip])
            if self.witness:
                args.extend(["--header",WITNESS_HEADER.decode()+": "+self.witness[1]])
        raw=command([*args,url+path],timeout=8)
        head,sep,body=raw.partition(b"\r\n\r\n")
        need(sep,"missing_http_headers")
        status=head.splitlines()[0].split()[1]
        if path=="/healthz":
            need(status==b"200" and parse(body).get("ok") is True,"reader_health")
            return
        need(status==b"401" and parse(body).get("message")=="authentication_required",
             "anonymous_finance_not_denied")
        matches=[x.split(b":",1)[1].strip() for x in head.splitlines()[1:]
                 if x.lower().startswith(WITNESS_HEADER.lower()+b":")]
        need(matches==([self.witness[1].encode()] if active else []),"unexpected_actual_upstream")

    def routed(self,name):
        new=name==self.new
        cid=self.cid if new else self.p["writer_id"]
        ip=private_ip(obj("container",cid))
        proxy=obj("container",self.p["nginx_id"])
        pid=proxy["State"]["Pid"]
        need(identity(proxy)==self.core["nginx"] and type(pid) is int and pid>1,"nginx_identity")
        # Use host tools with only the proxy network namespace, not its filesystem.
        ips=command(["/usr/bin/nsenter","--target",str(pid),"--net","/usr/bin/dig","-r",
                     "@127.0.0.11","+short","+tries=1","+time=2",name+".","A"]).decode().splitlines()
        need(ips and set(ips)=={ip},"ambiguous_upstream_dns")
        if new: need(self.witness and self.witness[0]==ip,"reader_ip_changed")
        self.anonymous(cid,"/healthz")
        self.anonymous(cid,PREFIX+"report")
        for n in range(5):
            try:
                for kind in ("report","export","history"):
                    self.anonymous(cid,PREFIX+kind,routed=True,active=new and kind!="history")
                break
            except (RuntimeError,OSError):
                if n==4: raise
                time.sleep(0.5)
        self.check(new)

    def create(self,image,revision,name,paths,*,shadow=None):
        if shadow is not None:
            need(type(shadow) is Shadow and set(paths)==set(DB)|{"/synthetic"} and
                 all(Path(v[0]).parent==self.state for v in paths.values()) and
                 {v[1:] for v in paths.values()}.isdisjoint(v[1:] for v in self.paths.values()),
                 "shadow_live_mount_refused")
        image_cfg=obj("image",image)["Config"]
        old=image==LEGACY_IMAGE
        if old:
            need(shadow is not None and revision==LEGACY_REV and "/synthetic" in paths and
                 legacy_executable(obj("container",self.p["writer_id"]))==self.old_exe,"legacy_shadow_only")
            legacy_image_contract(image_cfg)
            shadow.env.update(GIN_MODE="release",PORT="3011")
        else:
            need(image==self.scope["image_id"] and revision==self.scope["revision"] and
             image_cfg["Entrypoint"]==["/ztapi-finance"] and image_cfg["User"]=="10001:10001" and
             image_cfg["Labels"].get("org.opencontainers.image.revision")==revision and
             not any(image_cfg.get(k) for k in ("Cmd","Volumes","Healthcheck","OnBuild")) and
             all(v.split("=",1)[0] in {"PATH","TZ","GOMAXPROCS","GOMEMLIMIT"} for v in image_cfg.get("Env") or []),
             "image_contract")
        args=["create","--pull=never","--name",name,"--network","none" if shadow else "ztapi_app","--read-only",
              "--user=10001:10001","--cap-drop=ALL","--security-opt=no-new-privileges",
              "--memory=256m","--cpus=0.5","--pids-limit=64","--tmpfs=/tmp:rw,noexec,nosuid,size=16m",
              "--log-driver=none","--restart="+("no" if shadow else "unless-stopped"),"--env-file=/dev/stdin"]
        if old:
            args.extend(["--entrypoint=/candidate","--no-healthcheck","--mount",
                         f"type=bind,src={LEGACY_FILE},dst=/candidate,readonly"])
        for dst,(src,*_) in paths.items():
            need("," not in src,"bind_path")
            args.extend(["--mount",f"type=bind,src={src},dst={dst},readonly"])
        env=shadow.env if shadow else reader_env(self.env,revision)
        cid=docker(*args,image,data="".join(k+"="+v+"\n" for k,v in env.items()).encode()).decode().strip()
        need(re.fullmatch(HEX,cid),"container_creation_unknown")
        return cid

    def start(self,cid):
        docker("network","connect","ztapi_data",cid)
        docker("start",cid)

    def shadow(self,image,rev,paths,month=None):
        name="ztapi-finance-gray-shadow-"+os.urandom(8).hex()
        fixture=Shadow(rev)
        cid=self.create(image,rev,name,paths,shadow=fixture)
        try:
            docker("start",cid)
            pin=self.reader(cid,image,rev,paths,name,fixture)
            for n in range(10):
                try:
                    result=fixture.report(obj("container",cid),month or self.p["month"],month is None)
                    break
                except (RuntimeError,OSError):
                    if n==9: raise
                    time.sleep(0.5)
            need(pin==self.reader(cid,image,rev,paths,name,fixture),"shadow_process_changed")
            self.runs.append({**pin,"month":month or self.p["month"],"source_revision":rev,
                              "exe_sha256":LEGACY_SHA if image==LEGACY_IMAGE else self.scope["exe_sha256"]})
            return result
        finally:
            # ID came directly from our successful create, never a name lookup.
            docker("rm","-f",cid)

    def compare_live(self):
        # No authenticated GET against production. Recheck the immutable tested
        # snapshots and candidate health/denial before changing the route.
        frozen={dst:(str(self.state/("copy-"+dst[1:])),) for dst in (*DB,"/synthetic")}
        need(snapshot_hash(frozen)==self.record["snapshot_sha256"],"shadow_inputs_drift")
        self.anonymous(self.cid,"/healthz")
        self.anonymous(self.cid,PREFIX+"report")

    def can_restore(self):
        self.check(False)
        for dst in ("/support","/telegram-support"):
            safe_for_legacy_reader(Path(self.paths[dst][0])/DB[dst])
        self.anonymous(self.p["writer_id"],"/healthz")
        self.anonymous(self.p["writer_id"],PREFIX+"report")

    def prepare(self):
        need(not (self.state/"prepared.json").exists(),"state_already_prepared")
        self.check()
        for src,*_ in self.paths.values():
            need(not self.state.is_relative_to(Path(src)) and not Path(src).is_relative_to(self.state),
                 "staging_overlaps_live_mount")
        original=self.config()
        need(digest(original)==self.p["nginx_sha256"],"nginx_baseline_drift")
        render(original,self.old,self.new)
        self.routed(self.old)
        write_once(self.state/"nginx-before.conf",original)
        clones={}
        for dst,filename in {**DB,"/synthetic":"source.db"}.items():
            directory=self.state/("copy-"+dst[1:])
            directory.mkdir(mode=0o700)
            path=directory/filename
            if dst=="/synthetic":
                synthetic_source(path)
            else:
                snapshot(Path(self.paths[dst][0])/filename,path)
            # Parent state is root-only. Reader uid can traverse just the bind
            # it receives; it cannot traverse the host state directory.
            os.chown(directory,0,10001)
            os.chmod(directory,0o550)
            os.chown(path,0,10001)
            os.chmod(path,0o440)
            st=path.stat()
            clones[dst]=(str(directory),st.st_dev,st.st_ino)
        images=[(self.p["writer_image"],self.old_rev),(self.p["candidate_image"],self.p["revision"])]
        copies=snapshot_hash(clones)
        base=[self.shadow(image,rev,clones) for image,rev in images]
        history=history_digest(base[0])
        streams=[history_stream(r) for r in base]
        need(history_digest(base[1])==history and streams[0]==streams[1],"same_month_history_mismatch")
        month,real=history_ids([Path(clones[dst][0])/"support.db" for dst in
                                ("/support","/telegram-support")],self.p["month"])
        observed=base if month==self.p["month"] else [self.shadow(im,rev,clones,month) for im,rev in images]
        for i,report in enumerate(observed):
            selected=[row for row in report["customer_service_costs"] if row.get("call_id") in real]
            need(len(selected)==len(real) and {r["call_id"] for r in selected}==real,
                 "historical_receipt_not_observed")
            if month!=self.p["month"]:
                streams[i]+=history_stream(report)
        need(streams[0]==streams[1] and snapshot_hash(clones)==copies,"historical_receipt_mismatch")
        for label,raw in zip(("before","after"),streams):
            write_once(self.state/("history-"+label+".jsonl"),raw)
        channel,invoice,finance_fixture=invoice_copy(Path(clones["/data"][0])/"finance.db",self.state,self.p["month"])
        tmp=self.state/"fixtures"
        tmp.mkdir(mode=0o700)
        fixture=tmp/"support.db"
        snapshot(Path(clones["/telegram-support"][0])/"support.db",fixture)
        ids=seed(fixture,self.p["month"],channel)
        os.chown(tmp,0,10001)
        os.chmod(tmp,0o550)
        os.chown(fixture,0,10001)
        os.chmod(fixture,0o440)
        st=fixture.stat()
        injected={**clones,"/telegram-support":(str(tmp),st.st_dev,st.st_ino)}
        os.chown(finance_fixture.parent,0,10001)
        os.chmod(finance_fixture.parent,0o550)
        os.chown(finance_fixture,0,10001)
        os.chmod(finance_fixture,0o440)
        fs=finance_fixture.stat()
        injected["/data"]=(str(finance_fixture.parent),fs.st_dev,fs.st_ino)
        sample_hash=snapshot_hash(injected)
        results=[]
        for i,(image,rev) in enumerate(images):
            after=self.shadow(image,rev,injected)
            bills=[r for r in after["costs"] if r["channel_id"]==channel]
            need(len(bills)==1 and all(bills[0].get(k)==v for k,v in invoice.items()),"missing_synthetic_invoice")
            results.append(check_cases(base[i],after,ids,bool(i)))
        need(snapshot_hash(injected)==sample_hash and snapshot_hash(clones)==copies,"fixture_snapshot_changed")
        self.check()
        need(self.config()==original,"prepare_route_drift")
        self.cid=self.create(*images[1],self.new,self.paths)
        write_once(self.state/"candidate-id.json",encoded(self.cid))
        self.start(self.cid)
        self.check()
        self.anonymous(self.cid,"/healthz")
        self.anonymous(self.cid,PREFIX+"report")
        self.witness=(private_ip(obj("container",self.cid)),os.urandom(16).hex())
        render(original,self.old,self.new,self.witness)
        prepared=dict(version=STATE_VERSION,plan_sha256=fingerprint(self.p),core=self.core,
                      legacy_executable=self.old_exe,baseline_revision=LEGACY_REV,
                      scope_sha256=self.p["scope_sha256"],candidate_exe_sha256=self.scope["exe_sha256"],
                      source_json_sha256=self.scope["source_json_sha256"],server_sha256=self.scope["server_sha256"],
                      ci_run_ids=self.scope["ci_run_ids"],
                      reader=identity(obj("container",self.cid)),mounts_sha256=fingerprint(self.paths),
                      month=self.p["month"],historical_report_sha256=history,
                      historical_receipt_month=month,historical_receipt_count=len(real),
                      baseline_month_invoice_count=len(base[0]["costs"]),fixture_invoice_origin="synthetic_only",
                      report_scope="frozen_finance_and_support_synthetic_main",shadow_processes=self.runs,
                      witness=self.witness,
                      snapshot_sha256=copies,fixture_sha256=sample_hash,
                      history_sha256=digest(streams[0]),history_rows=len(streams[0].splitlines()),
                      deployed_cases=results[0],candidate_cases=results[1])
        write_once(self.state/"prepared.json",encoded(prepared))
        return prepared

    def load(self):
        data=diskjson(self.state/"prepared.json")
        self.cid=data["reader"]["container_id"]
        self.witness=tuple(data["witness"])
        witness_text(self.witness)
        need(re.fullmatch(HEX,self.cid) and data["version"]==STATE_VERSION and
             data["plan_sha256"]==fingerprint(self.p) and data["core"]==self.core and
             data["mounts_sha256"]==fingerprint(self.paths) and data["legacy_executable"]==self.old_exe and
             data["baseline_revision"]==LEGACY_REV and data["scope_sha256"]==self.p["scope_sha256"] and
             data["candidate_exe_sha256"]==self.scope["exe_sha256"] and
             all(data[k]==self.scope[k] for k in ("server_sha256","source_json_sha256","ci_run_ids")),
             "prepared_identity_drift")
        self.record=data

    def verify(self):
        self.check()
        conf=self.config()
        restore(conf,self.old,self.new,self.witness)
        self.routed(self.new)
        reader=identity(obj("container",self.cid))
        need(reader==self.record["reader"] and self.config()==conf,"reader_or_route_replaced")
        return dict(version=STATE_VERSION,phase="active",revision=self.p["revision"],
                    **{k:v for k,v in self.record.items() if k in
                       ("baseline_revision","legacy_executable","candidate_exe_sha256","scope_sha256",
                        "server_sha256","source_json_sha256","ci_run_ids")},
                    month=self.p["month"],writer=self.core["writer"],reader=reader,nginx=self.core["nginx"],
                    main=self.core["main"],route_sha256=digest(conf),mounts_sha256=fingerprint(self.paths),
                    prepared_sha256=fingerprint(self.record),observed_at=int(time.time()),
                    historical_report_sha256=self.record["historical_report_sha256"],
                    production_check="process_mounts_actual_upstream_and_anonymous_denial",
                    cases=self.record["candidate_cases"])



@contextmanager
def lock(state,readonly):
    import fcntl
    # Verification is re-entrant from E: no dependency on E's operation lock.
    fd=os.open(state/"finance.lock",os.O_CREAT|os.O_RDWR|os.O_NOFOLLOW,0o600)
    try:
        fcntl.flock(fd,(fcntl.LOCK_SH if readonly else fcntl.LOCK_EX)|fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


def main():
    p=argparse.ArgumentParser(description=__doc__,allow_abbrev=False)
    p.add_argument("action",choices=("prepare","activate","verify","rollback"))
    p.add_argument("--state",required=True,type=Path)
    p.add_argument("--confirm")
    a=p.parse_args()
    need(sys.platform=="linux" and os.geteuid()==0,"authorized_local_linux_root_required")
    state=a.state
    need(state.resolve(strict=True)==state and state.is_dir() and state.stat().st_uid==0 and
         stat.S_IMODE(state.stat().st_mode)==0o700,"protected_state_dir")
    os.umask(0o077)
    with lock(state,a.action=="verify"):
        plan=diskjson(state/"plan.json")
        pinned(plan)
        if a.action in ("activate","rollback"):
            need(a.confirm==plan["revision"],"explicit_revision_required")
        host=Host(state,plan)
        if a.action=="prepare":
            return host.prepare()
        host.load()
        if a.action=="verify":
            return host.verify()
        with host.config_lock():
            if a.action=="activate":
                need(identity(obj("container",host.cid))==host.record["reader"],"activation_baseline_drift")
                return transition(host,True)
            transition(host,False)
            return dict(version=STATE_VERSION,phase="restored",writer=host.core["writer"],
                        nginx=host.core["nginx"],route_sha256=digest(host.config()))


if __name__=="__main__":
    try:
        print(json.dumps(main(),sort_keys=True))
    except Exception as exc:
        code=str(exc) if type(exc) is RuntimeError and re.fullmatch("[a-z_]+",str(exc)) else "operation_blocked"
        print(json.dumps({"phase":"blocked","reason":code}),file=sys.stderr)
        sys.exit(1)
