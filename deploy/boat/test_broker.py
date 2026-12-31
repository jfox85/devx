import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

import broker


class ProviderTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        broker.ROOT = Path(tmp.name)
        broker.leases.clear()
        broker.repos.clear()
        broker.repos["devx"] = ("owner/devx", 123, "owner")
        self.request = dict(Request="a" * 32, Project="devx")
        self.spawn = patch.object(broker, "spawn").start()
        self.addCleanup(patch.stopall)

    def test_replay_and_restart(self):
        broker.start(self.request)
        broker.start(self.request)
        lease = next(iter(broker.leases.values()))
        self.assertEqual(self.spawn.call_count, 1)
        self.assertEqual(broker.read(next(broker.ROOT.glob("*.json"))), lease)
        with self.assertRaises(ValueError):
            broker.start({**self.request, "Project": "other"})
        with self.assertRaises(KeyError):
            broker.finish("MacBook")

    def test_stop_disables_credentials_before_provider_io(self):
        broker.start(self.request)
        lease = next(iter(broker.leases.values()))
        lease.update(vm="bx_test", State="connected")
        self.assertTrue(broker.available(lease))
        broker.finish(lease["Worker"])
        broker.finish(lease["Worker"])
        self.assertFalse(broker.available(lease))
        self.assertEqual(self.spawn.call_count, 2)
        with patch.object(
            broker, "boat", return_value={"sandbox": {"state": "stopped"}}
        ) as provider:
            broker.stop(lease)
            self.assertTrue(
                all(call.args[0] == "info" for call in provider.call_args_list)
            )
        self.assertEqual(lease["State"], "stopped")

    def test_expired_and_transferred_repositories(self):
        broker.start(self.request)
        lease = next(iter(broker.leases.values()))
        lease.update(State="connected", Deadline=int(time.time()) - 1)
        with self.assertRaises(ValueError):
            broker.token(lease)
        broker.repos["devx"] = ("owner/devx", 456, "owner")
        with self.assertRaises(ValueError):
            broker.mint(lease)

    def test_pause_resume_and_finish(self):
        broker.start(self.request)
        lease = next(iter(broker.leases.values()))
        worker = lease["Worker"]
        lease.update(vm="bx_test", State="connected")
        broker.finish(worker, pause=True)
        snapshot = dict(id="bx_test", state="stopped", snapshotAvailable=True,
                        stoppedAt=broker.datetime.datetime.now(broker.datetime.timezone.utc).isoformat(),
                        labels={"devx": worker}, environment="devx-workers", visibility="private")
        with patch.object(broker, "boat", return_value={"sandbox": snapshot}) as provider:
            broker.stop(lease)
            self.assertEqual(lease["State"], "paused")
            self.assertFalse(broker.available(lease))
            broker.repos["devx"] = ("owner/devx", 456, "owner")
            with self.assertRaises(ValueError):
                broker.resume(worker)
            broker.repos["devx"] = ("owner/devx", 123, "owner")
            old = lease["Token"]
            broker.resume(worker)
            self.assertNotEqual(old, lease["Token"])
            broker.resume(worker)
            self.assertEqual(self.spawn.call_count, 3)
            with patch.object(broker, "runtime"), patch.object(broker, "tunnels"):
                provider.side_effect = [{"sandbox": snapshot}, {}, {"sandbox": {"state": "running"}}]
                broker.restore(lease)
                provider.side_effect = None
            self.assertEqual(lease["State"], "connected")
            self.assertEqual(provider.call_args_list[-2].args[:2], ("resume", "bx_test"))
            broker.finish(worker)
            broker.stop(lease)
            self.assertEqual(lease["State"], "stopped")
            with self.assertRaises(ValueError):
                broker.resume(worker)
