"""Linux host-file tests in a disposable chroot. No Docker or host configuration."""
import os
import hashlib
from pathlib import Path
import stat
import sys
import tempfile
import unittest
from unittest.mock import patch

import gray_finance as f


@unittest.skipUnless(sys.platform == "linux" and os.geteuid() == 0, "needs local Linux chroot")
class HostConfTests(unittest.TestCase):
    def run_fixture(self, scenario):
        import ctypes
        import fcntl
        import traceback
        # Use a child so no test can reach the host after creating its fixed /opt path.
        with tempfile.TemporaryDirectory() as td:
            pid = os.fork()
            if pid:
                _, status = os.waitpid(pid, 0)
                self.assertEqual(os.waitstatus_to_exitcode(status), 0, scenario)
                return
            try:
                os.chroot(td)
                os.chdir("/")
                if scenario.startswith("exe_"):
                    self.check_exe(scenario)
                    os._exit(0)
                if scenario=="new_digest":
                    proc=Path("/proc/85")
                    (proc/"root").mkdir(parents=True)
                    exe=proc/"root/ztapi-finance"
                    exe.write_bytes(b"dedicated fixture")
                    (proc/"exe").symlink_to(exe)
                    (proc/"status").write_bytes(b"Uid:\t10001 10001 10001 10001\nGid:\t10001 10001 10001 10001\n")
                    o={"State":{"Pid":85},"Config":{"User":"10001:10001"}}
                    approved=hashlib.sha256(exe.read_bytes()).hexdigest()
                    self.assertEqual(f.executable_pin(o,approved)["sha256"],approved)
                    exe.write_bytes(b"relabelled mixed binary")
                    with self.assertRaisesRegex(RuntimeError,"finance_exe_changed"): f.executable_pin(o,approved)
                    os._exit(0)
                if scenario.startswith("db_"):
                    self.check_db_aliases(scenario)
                    os._exit(0)
                base = Path("/opt/ztapi/production-runtime/nginx/conf.d")
                base.mkdir(parents=True)
                target = base/"default.conf"
                target.write_bytes(b"before")
                target.chmod(0o600)
                other = base/"untouched.conf"
                other.write_bytes(b"unrelated")
                proc = Path("/proc/55/root/etc/nginx")
                proc.mkdir(parents=True)
                (proc/"conf.d").symlink_to(base, target_is_directory=True)
                pin = {"Id":"a"*64,"Name":"/ztapi-nginx-1","Image":"old-image",
                       "State":{"Pid":55,"StartedAt":"start","Status":"running","Paused":False,"Restarting":False},
                       "Mounts":[dict(Source=str(base),Destination="/etc/nginx/conf.d",Type="bind",RW=False)]}
                host = object.__new__(f.Host)
                host.p = {"nginx_id":pin["Id"]}
                host.core = {"nginx":f.identity(pin)}
                with patch.object(f,"obj",return_value=pin), patch.object(f,"docker",side_effect=AssertionError):
                    if scenario == "rw": pin["Mounts"][0]["RW"] = True
                    if scenario == "source": pin["Mounts"][0]["Source"] = str(base.parent)
                    if scenario == "nested": pin["Mounts"].append(dict(Destination="/etc/nginx/conf.d/default.conf"))
                    if scenario == "perms": target.chmod(0o640)
                    if scenario == "parents": base.parent.chmod(0o777)
                    if scenario == "symlink":
                        target.unlink()
                        target.symlink_to(other)
                    if scenario == "inode":
                        (proc/"conf.d").unlink()
                        (proc/"conf.d").mkdir()
                        (proc/"conf.d/default.conf").write_bytes(b"before")
                    if scenario in ("rw","source","nested","perms","parents","symlink","inode"):
                        with self.assertRaises((RuntimeError,OSError)): host.config()
                    else:
                        with host.config_lock():
                            old = host.config()
                            if scenario == "replaced":
                                target.rename(base/"previous")
                                target.write_bytes(old)
                                target.chmod(0o600)
                                with self.assertRaises(RuntimeError): host.replace(old,b"new")
                            elif scenario == "digest":
                                target.write_bytes(b"other owner")
                                with self.assertRaises(RuntimeError): host.replace(old,b"new")
                                self.assertEqual(target.read_bytes(),b"other owner")
                            elif scenario == "race":
                                exchange=f.exchange_conf
                                swapped=[]
                                def race(fd,name):
                                    self.assertFalse(name.endswith(".conf"))
                                    if not swapped:
                                        external=base/".different-tmp"
                                        external.write_bytes(b"other operator")
                                        external.chmod(0o600)
                                        external.replace(target)
                                        swapped.append(1)
                                    return exchange(fd,name)
                                with patch.object(f,"exchange_conf",side_effect=race):
                                    with self.assertRaises(RuntimeError): host.replace(old,b"new")
                                self.assertEqual(host.config(),b"other operator")
                            elif scenario == "fsync":
                                real = os.fsync
                                tripped = []
                                def fail_once(fd):
                                    if stat.S_ISDIR(os.fstat(fd).st_mode) and target.read_bytes()==b"new" and not tripped:
                                        tripped.append(1)
                                        raise OSError("injected")
                                    return real(fd)
                                with patch.object(f.os,"fsync",side_effect=fail_once):
                                    with self.assertRaises((OSError,RuntimeError)): host.replace(old,b"new")
                                self.assertTrue(tripped)
                                self.assertEqual(host.config(),old)
                            else:
                                with self.assertRaises(BlockingIOError):
                                    with host.config_lock(): pass
                                host.replace(old,b"new")
                                self.assertEqual(host.config(),b"new")
                                st=target.lstat()
                                self.assertEqual((st.st_uid,st.st_gid,stat.S_IMODE(st.st_mode)),(0,0,0o600))
                                host.replace(b"new",old)
                                self.assertEqual(host.config(),b"before")
                    self.assertEqual(other.read_bytes(),b"unrelated")
                    self.assertFalse([p for p in base.iterdir() if p.name.startswith(".gray-")])
            except BaseException:
                traceback.print_exc(limit=3)
                os._exit(1)
            os._exit(0)

    def test_fixed_bind_and_protected_metadata(self):
        for case in ("rw","source","nested","perms","parents","symlink","inode"):
            with self.subTest(case=case): self.run_fixture(case)

    def test_compare_exchange_readback_and_recovery(self):
        for case in ("ok","replaced","digest","race","fsync"):
            with self.subTest(case=case): self.run_fixture(case)

    def check_db_aliases(self,case):
        root=Path("/srv/ztapi-data/production-sidecars")
        root.mkdir(parents=True)
        Path("/opt").mkdir()
        visible=Path("/proc/55/root")
        visible.mkdir(parents=True)
        mounts=[]
        expected={}
        for dest,service in (("/data","ztapi-finance"),("/support","ztapi-support"),
                             ("/telegram-support","ztapi-telegram-support")):
            data=root/service/"data"
            data.mkdir(parents=True)
            path=data/f.DB[dest]
            path.touch(mode=0o600)
            data.chmod(0o700)
            os.chown(data,10001,10001)
            os.chown(path,10001,10001)
            # Stand-in for a bind: use the actual synthetic directory/file stat
            # for the mounted view, without requiring CAP_SYS_ADMIN in CI.
            (visible/dest[1:]).symlink_to(data)
            alias=Path("/opt")/service
            alias.symlink_to(data.parent)
            mounts.append(dict(Type="bind",RW=dest=="/data",Destination=dest,Source=str(alias/"data")))
            expected[dest]=(str(data),path.stat().st_dev,path.stat().st_ino)
        o={"State":{"Pid":55},"Mounts":mounts}
        real=os.lstat
        def mounted(p):
            return os.stat(p) if str(p).startswith(str(visible)+"/") else real(p)
        with patch.object(f.gray_paths,"_lstat",side_effect=mounted):
            if case=="db_foreign":
                alias=Path("/opt/ztapi-support")
                alias.unlink()
                alias.symlink_to(root/"ztapi-telegram-support")
            if case=="db_inode":
                (visible/"support").unlink()
                (visible/"support").symlink_to(root/"ztapi-telegram-support/data")
            if case=="db_ok":
                self.assertEqual(f.mounts(o,False),expected)
                for m in mounts:
                    m["RW"]=False
                    m["Source"]=expected[m["Destination"]][0]
                self.assertEqual(f.mounts(o,True),expected)
            else:
                with self.assertRaises(RuntimeError): f.mounts(o,False)

    def test_only_fixed_migration_aliases_on_real_mounts(self):
        for case in ("db_ok","db_foreign","db_inode"):
            with self.subTest(case=case): self.run_fixture(case)

    def check_exe(self,case):
        src=f.LEGACY_FILE
        src.parent.mkdir(parents=True)
        src.write_bytes(b"fixture")
        src.chmod(0o555)
        proc=Path("/proc/55")
        (proc/"root").mkdir(parents=True)
        (proc/"root/candidate").symlink_to(src)
        (proc/"exe").symlink_to(src)
        (proc/"status").write_text("Uid:\t10001\t10001\t10001\t10001\nGid:\t10001\t10001\t10001\t10001\n")
        mount=dict(Type="bind",Source=str(src),Destination="/candidate",RW=False)
        obj=dict(Path="/candidate",Image=f.LEGACY_IMAGE,Args=[],Config={"User":"10001:10001"},
                 State={"Pid":55},Mounts=[mount,*[dict(Type="bind",Destination=k) for k in f.DB]])
        if case=="exe_rw": mount["RW"]=True
        if case=="exe_extra": obj["Mounts"].append(dict(Type="bind",Destination="/extra"))
        if case=="exe_substitute":
            other=src.with_suffix(".other")
            other.write_bytes(b"fixture")
            (proc/"exe").unlink()
            (proc/"exe").symlink_to(other)
        if case=="exe_hash": src.write_bytes(b"corrupt")
        if case=="exe_mode": src.chmod(0o755)
        if case=="exe_parent": src.parent.chmod(0o777)
        with patch.object(f,"LEGACY_SIZE",7), patch.object(f,"LEGACY_SHA",hashlib.sha256(b"fixture").hexdigest()):
            if case=="exe_ok":
                found=f.legacy_executable(obj)
                self.assertEqual((found["dev"],found["ino"]),(src.stat().st_dev,src.stat().st_ino))
            else:
                with self.assertRaises(RuntimeError): f.legacy_executable(obj)

    def test_fixed_old_executable_is_the_running_inode(self):
        for case in ("exe_ok","exe_rw","exe_extra","exe_substitute","exe_hash","exe_mode","exe_parent"):
            with self.subTest(case=case): self.run_fixture(case)

    def test_candidate_process_bytes_are_bound_to_the_approved_build(self):
        self.run_fixture("new_digest")


class DedicatedArtifactTests(unittest.TestCase):
    def test_only_legacy_shadow_gets_the_file_and_fresh_environment(self):
        from unittest.mock import Mock
        h=object.__new__(f.Host)
        h.state=Path("/private-state")
        h.paths={dst:("/live"+dst,10,i) for i,dst in enumerate(f.DB)}
        clones={dst:(str(h.state/("copy-"+dst[1:])),20,i) for i,dst in enumerate((*f.DB,"/synthetic"))}
        image="sha256:"+"b"*64
        rev="a"*40
        h.scope=dict(image_id=image,revision=rev)
        h.p={"writer_id":"w"}
        h.old_exe={"ino":3,"dev":4,"sha256":f.LEGACY_SHA}
        h.env={"FINANCE_READ_DSN":"DO_NOT_INHERIT","ZTAPI_SESSION_SIGNING_KEY":"DO_NOT_COPY"}
        old={"Config":dict(User="ztapi",Entrypoint=["/usr/local/bin/ztapi-finance"],
                           Env=["PORT=80","PATH=/bin","GIN_MODE=release"])}
        new={"Config":dict(User="10001:10001",Entrypoint=["/ztapi-finance"],Env=[],
                           Labels={"org.opencontainers.image.revision":rev})}
        run=Mock(return_value=b"3"*64)
        with patch.object(f,"obj",side_effect=lambda kind,id:old if id==f.LEGACY_IMAGE else new), \
                patch.object(f,"legacy_executable",return_value=h.old_exe),patch.object(f,"docker",run):
            with self.assertRaises(RuntimeError): h.create(f.LEGACY_IMAGE,f.LEGACY_REV,"no",h.paths)
            with self.assertRaises(RuntimeError):
                h.create(f.LEGACY_IMAGE,f.LEGACY_REV,"no",{**clones,"/support":h.paths["/support"]},
                         shadow=f.Shadow(f.LEGACY_REV))
            run.assert_not_called()
            h.create(f.LEGACY_IMAGE,f.LEGACY_REV,"old",clones,shadow=f.Shadow(f.LEGACY_REV))
            args=run.call_args.args
            self.assertEqual(args[args.index("--network")+1],"none")
            self.assertEqual(args[-1],f.LEGACY_IMAGE)
            self.assertIn("--entrypoint=/candidate",args)
            self.assertIn("--no-healthcheck",args)
            self.assertEqual(args.count("--mount"),5)
            self.assertIn(f"type=bind,src={f.LEGACY_FILE},dst=/candidate,readonly",args)
            env=run.call_args.kwargs["data"]
            self.assertNotIn(b"DO_NOT",env)
            self.assertIn(b"FINANCE_READ_DRIVER=sqlite\n",env)
            h.create(image,rev,"new",clones,shadow=f.Shadow(rev))
            args=run.call_args.args
            self.assertNotIn("--entrypoint=/candidate",args)
            self.assertEqual(args.count("--mount"),4)
            self.assertEqual(args[-1],image)
            old["Config"]["Env"].append("EXTRA=not_approved")
            with self.assertRaisesRegex(RuntimeError,"legacy_base_image"):
                h.create(f.LEGACY_IMAGE,f.LEGACY_REV,"no",clones,shadow=f.Shadow(f.LEGACY_REV))

    def test_scope_rejects_mixed_pricing_or_old_release(self):
        from copy import deepcopy
        # Independent list from D's recipe; do not build the expected fixture from the verifier.
        paths=sorted(["server/finance/support_usage.go","server/finance/support_usage_test.go",
                      "server/support/provider.go","server/support/provider_types.go","server/support/provider_haiku.go",
                      "server/support/provider_haiku_test.go","server/support/provider_haiku_reader_test.go"])
        p={"revision":"a"*40,"candidate_image":"sha256:"+"b"*64}
        source=dict(public_commit=f.PUBLIC_BASE,baseline_revision=f.LEGACY_REV,baseline_server_tree=f.BASE_TREE,
                    public_manifest_sha256=f.BASE_MANIFEST,changed_paths=paths,server_sha256="7"*64,
                    baseline_remainder_sha256="3"*64,candidate_remainder_sha256="3"*64)
        ci=dict(repository="example/private",head_sha=p["revision"],workflow_id=42,run_id=11,
                run_sha256="6"*64,jobs_sha256="7"*64)
        d=dict(schema="finance-support-reader-v1",revision=p["revision"],image_id=p["candidate_image"],
               source_json_sha256="1"*64,exe_sha256="2"*64,server_sha256=source["server_sha256"],
               ci_run_ids=[11,22],private_ci=ci,public_ci={**ci,"run_id":22,"head_sha":"c"*40,"repository":"Mandked4bz/ztapi-source"})
        f.check_scope(d,p,source)
        for bad in [sorted(paths+[extra]) for extra in ("server/finance/xcloud_pricing.go","server/finance/http.go",
                    "server/finance/types.go","server/support/store.go",paths[0])]+[paths[::-1]]+[
                    [x for x in paths if x!=missing] for missing in paths]:
            with self.assertRaises(RuntimeError): f.check_scope(d,p,{**source,"changed_paths":bad})
        for delta in (dict(candidate_remainder_sha256="4"*64),dict(public_manifest_sha256="5"*64),
                      dict(baseline_revision="0"*40),dict(server_sha256="1"*64)):
            with self.assertRaises(RuntimeError): f.check_scope(d,p,{**source,**delta})
        for delta in (dict(revision="8b511665"+"0"*32),dict(revision=f.LEGACY_REV),dict(image_id=f.LEGACY_IMAGE),
                      dict(ci_run_ids=[22,11]),dict(exe_sha256=f.LEGACY_SHA)):
            with self.subTest(fields=list(delta)), self.assertRaises(RuntimeError):
                f.check_scope({**d,**delta},{**p,**({"revision":delta["revision"]} if "revision" in delta else {})},source)
        run=dict(id=11,workflow_id=42,head_sha=p["revision"],repository={"id":55,"full_name":"example/private"},
                 path=".github/workflows/ztapi-financial-ci.yml",status="completed",conclusion="success")
        names=["media-commercial-gates","commercial-finance","financial-integrity","usdt-settled-replay","health-integrity"]
        jobs=dict(total_count=5,jobs=[dict(id=i+1,name=n,head_sha=p["revision"],run_id=11,status="completed",
                                          conclusion="success") for i,n in enumerate(names)])
        self.assertEqual(f.check_ci(run,jobs,ci),55)
        for k,v in (("head_sha","0"*40),("run_id",22),("conclusion","skipped")):
            bad=deepcopy(jobs)
            bad["jobs"][0][k]=v
            with self.assertRaises(RuntimeError): f.check_ci(run,bad,ci)
        files={"source.json":f.encoded(source)+b"\n"}
        for i,kind in enumerate(("private","public")):
            pins=d[kind+"_ci"]
            current={**run,"id":pins["run_id"],"head_sha":pins["head_sha"],
                     "repository":{"id":i+1,"full_name":pins["repository"]}}
            rr=f.encoded(current)
            jj=f.encoded({**jobs,"jobs":[{**r,"run_id":pins["run_id"],"head_sha":pins["head_sha"]} for r in jobs["jobs"]]})
            files[kind+"-ci.json"],files[kind+"-ci-jobs.json"]=rr,jj
            pins.update(run_sha256=f.digest(rr),jobs_sha256=f.digest(jj))
        d["source_json_sha256"]=f.digest(files["source.json"])
        files["scope.json"]=f.encoded(d)
        plan={**p,"scope_sha256":f.digest(files["scope.json"])}
        with patch.object(f,"private_bytes",side_effect=lambda path,*args:files[path.name]):
            self.assertEqual(f.read_scope(Path("scope.json"),plan),d)
            for name in files:
                files[name]+=b" "
                with self.assertRaises(RuntimeError): f.read_scope(Path("scope.json"),plan)
                files[name]=files[name][:-1]
