import json
import unittest
from unittest.mock import patch

import flow_cas_native as probe


class OpenFlowRecoveryObservation(unittest.TestCase):
    def setUp(self):
        self.before = {
            **{key: f"original-{key}" for key in probe.EXACT_IDENTITIES},
            **dict.fromkeys(probe.EPOCHS, "1"),
            "selector": probe.SELECTOR,
            "connection_context": dict(probe.IDLE, epoch="1", ownership="unknown"),
            "tables_version": "7",
            "state": "empty",
            "rule": None,
        }
        self.after = {**self.before, "tables_version": "8", "state": "present", "rule": probe.RULE}
        self.args = probe.params_for(self.before)
        self.calls = []

    def control(self, command, args):
        self.calls.append("receipt")
        self.assertEqual((command, args), (probe.RECEIPT, self.args))
        return {"error": None, "result": json.dumps(probe.expected_ack(args, self.before))}

    def recover(self, observation):
        def observe(fixture, identities):
            self.calls.append("observation")
            self.assertIs(fixture, self)
            self.assertEqual(identities, [self.before[key] for key in probe.EXACT_IDENTITIES])
            return observation

        with patch.object(probe, "context_sample", side_effect=observe):
            return probe.recover_reply(self, self.args, self.before)

    def test_reads_the_exact_post_image_after_the_original_receipt(self):
        self.assertEqual(self.recover(self.after), "fixture-commit-observed")
        self.assertEqual(self.calls, ["receipt", "observation"])

    def test_receipt_cannot_establish_recovery_after_scope_or_post_image_changes(self):
        context = self.after["connection_context"]
        for observation in (
            None,
            self.before,
            {**self.after, "tables_version": "9"},
            {**self.after, "connection_context": {**context, "epoch": "2"}},
        ):
            with self.subTest(observation=observation):
                self.assertEqual(self.recover(observation), "recovery-required")

    def test_missing_receipt_does_not_read_or_replay_the_operation(self):
        with patch.object(self, "control", return_value={
            "error": "LAB_FLOW_CAS_RECEIPT_UNAVAILABLE\n", "result": None,
        }) as control, patch.object(probe, "context_sample") as observe:
            self.assertEqual(probe.recover_reply(self, self.args, self.before), "recovery-required")
        control.assert_called_once_with(probe.RECEIPT, self.args)
        observe.assert_not_called()
