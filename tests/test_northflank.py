"""Проверка интервала readinessProbe по контракту Northflank."""
import json
from pathlib import Path
import unittest


def valid_period(seconds):
    return type(seconds) is int and 10 <= seconds <= 600


class NorthflankReadiness(unittest.TestCase):
    def test_period_limits(self):
        for seconds in (5, 9, 601, 10.5, "10", None):
            with self.subTest(seconds=seconds):
                self.assertFalse(valid_period(seconds))
        for seconds in (10, 600):
            self.assertTrue(valid_period(seconds))

    def test_template(self):
        template = Path(__file__).resolve().parents[1] / "deploy/northflank.json.in"
        checks = json.loads(template.read_text())["healthChecks"]
        probes = [check for check in checks if check["type"] == "readinessProbe"]
        self.assertEqual(len(probes), 1)
        self.assertTrue(valid_period(probes[0]["periodSeconds"]),
                        "periodSeconds должен быть целым числом от 10 до 600")


if __name__ == "__main__":
    unittest.main()
