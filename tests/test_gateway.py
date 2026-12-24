"""Проверка сборки маршрутов без доступа к облаку."""

from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "deploy"))
from gateway import render


class Gateway(unittest.TestCase):
    def test_http_and_websocket(self):
        spec = render("vm.example.org", "a" * 64, "b" * 64)
        self.assertNotIn("${", spec)
        root, paths = spec.split("  /api/v1/trip-events:")
        streams, http = paths.split("  /{path+}:")
        self.assertIn("  /api/v1/staff/access-events:", streams)
        events, staff = streams.split("  /api/v1/staff/access-events:")
        self.assertEqual(staff.count("https://vm.example.org/api/internal/staff/access-events"), 3)
        for stream in (events, staff):
            self.assertEqual(stream.count("X-Trip-Gateway-Key: '" + "b" * 64 + "'"), 3)
            self.assertEqual(stream.count("Authorization: '" + "a" * 64 + "'"), 3)
            self.assertNotIn("X-Yc-Apigateway-Websocket-", stream)
            connect, rest = stream.split("x-yc-apigateway-websocket-message:")
            self.assertIn("x-yc-apigateway-websocket-connect:", connect)
            self.assertIn("x-yc-apigateway-websocket-disconnect:", rest)
            for name in ("Cookie", "Origin"):
                self.assertIn(f"name: {name}, in: header, required: true", connect)
                self.assertIn(f"{name}: '{{{name}}}'", connect)
                self.assertNotIn(name, rest)
        self.assertEqual(events.count("https://vm.example.org/api/internal/trip-events"), 3)
        message = events.split("x-yc-apigateway-websocket-message:")[1].split("x-yc-apigateway-websocket-disconnect:")[0]
        self.assertIn("Content-Type: application/json", message)
        self.assertNotIn("b" * 64, root + http)
        self.assertNotIn("X-Yc-Apigateway-Websocket-", http)
        for name in ("Cookie", "Origin", "Content-Type", "Sec-Fetch-Site",
                     "X-Adventure-Generation", "X-Expected-Session-Binding", "Idempotency-Key"):
            self.assertIn(f"name: {name}, in: header, required: false", http)
            self.assertEqual(http.count(f"{name}: '{{{name}}}'"), 1)

    def test_invalid_settings(self):
        for host, key in (("nomads.devs.li", "b" * 64), ("vm.example.org", ""),
                          ("vm.example.org", "a" * 64)):
            with self.subTest(host=host), self.assertRaises(ValueError):
                render(host, "a" * 64, key)


if __name__ == "__main__":
    unittest.main()
