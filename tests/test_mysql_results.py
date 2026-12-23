"""Проверка обработки потока go test -json без подключения к MySQL."""

import json
from pathlib import Path
import subprocess
import sys
import unittest


CHECKER = Path(__file__).resolve().parents[1] / "scripts/check-mysql-tests.py"
NAMES = (
    "TestMySQLSessions", "TestMySQLOffers/revealed", "TestMySQLOffers/finished",
    "TestMySQLOffers/damaged", "TestMySQLOffers", "TestMySQLAnswer",
    "TestMySQLOffers/revealed/ReplacedSession",
    "TestMySQLOffers/revealed/ChosenQuote",
    "TestMySQLOffers/revealed/ConcurrentRestartDuringSearch",
    "TestMySQLOffers/finished/ReplacedSession",
    "TestMySQLOffers/finished/ChosenQuote",
    "TestMySQLAvailability",
    "TestMySQLAnswerFinish", "TestMySQLAnswerFinish/concurrent",
    "TestMySQLAnswerFinish/answer_first", "TestMySQLAnswerFinish/finish_first",
)
PASSES = [{"Action": "pass", "Test": name} for name in NAMES] * 2


class MySQLResultsTest(unittest.TestCase):
    def check_stream(self, events, expected):
        result = subprocess.run(
            [sys.executable, str(CHECKER)], text=True, capture_output=True,
            input="".join(json.dumps(event) + "\n" for event in events),
        )
        self.assertEqual(result.returncode, expected)
        self.assertNotIn("private-marker", result.stdout + result.stderr)
        return result.stdout.splitlines()

    def test_complete(self):
        lines = self.check_stream(PASSES + [{"Action": "output", "Output": "private-marker"}], 0)
        for name in NAMES:
            self.assertEqual(lines.count(f"PASS: {name}"), 2)

    def test_skipped_subtests_with_passing_parent(self):
        events = [dict(e, Action="skip") if "/" in e["Test"] else e for e in PASSES]
        self.check_stream(events, 1)

    def test_missing_or_repeated(self):
        for index, name in enumerate(NAMES):
            with self.subTest(missing=name):
                self.check_stream(PASSES[:index] + PASSES[index + 1:], 1)
        self.check_stream(PASSES + PASSES[:1], 1)

    def test_failures_and_unexpected_skip(self):
        for action in ("fail", "skip"):
            self.check_stream(PASSES + [{"Action": action, "Test": "private-marker"}], 1)
        self.check_stream(PASSES + [{"Action": "fail"}], 1)


if __name__ == "__main__":
    unittest.main()
