"""Проверка сборки маршрутов без доступа к облаку."""

import json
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
        events, http = paths.split("  /{path+}:")
        for operation in ("connect", "message", "disconnect"):
            self.assertIn(f"x-yc-apigateway-websocket-{operation}:", events)
        self.assertEqual(events.count("https://vm.example.org/api/internal/trip-events"), 3)
        self.assertEqual(events.count("X-Trip-Gateway-Key: '" + "b" * 64 + "'"), 3)
        message = events.split("x-yc-apigateway-websocket-message:")[1].split("x-yc-apigateway-websocket-disconnect:")[0]
        self.assertIn("Content-Type: application/json", message)
        self.assertNotIn("b" * 64, root + http)
        self.assertNotIn("X-Yc-Apigateway-Websocket-", http)
        for name in ("Cookie", "Origin", "Content-Type", "Sec-Fetch-Site",
                     "X-Adventure-Generation", "Idempotency-Key"):
            self.assertIn(f"name: {name}, in: header, required: false", http)
            self.assertEqual(http.count(f"{name}: '{{{name}}}'"), 1)

    def test_only_websocket_operations_forward_gateway_metadata(self):
        spec = render("vm.example.org", "a" * 64, "b" * 64)
        root, rest = spec.split("  /api/v1/trip-events:")
        events, http = rest.split("  /{path+}:")
        for op in ("connect", "message", "disconnect"):
            with self.subTest(operation=op):
                block = events.split(f"x-yc-apigateway-websocket-{op}:")[1]
                block = block.split("x-yc-apigateway-websocket-")[0]
                params, integration = block.split("x-yc-apigateway-integration:")
                for suffix in ("Connection-Id", "Event-Type"):
                    name = "X-Yc-Apigateway-Websocket-" + suffix
                    self.assertEqual(params.count(f"name: {name}, in: header"), 1)
                    self.assertEqual(integration.count(f"{name}: '{{{name}}}'"), 1)
                    self.assertNotIn(name, root + http)
                self.assertNotIn("*", integration)

    def test_generation_limit_before_http_integration(self):
        spec = render("vm.example.org", "a" * 64, "b" * 64)
        http = spec.split("  /{path+}:")[1]
        self.assertIn("x-yc-apigateway-validator:", http)
        self.assertIn("validateRequestParameters: true", http)
        self.assertIn("name: X-Adventure-Generation, in: header, required: false, "
                      "schema: {type: string, maxLength: 43}", http)
        handler = http.split("validationErrorHandler:")[1].split("      parameters:")[0]
        self.assertIn("statusCode: 409", handler)
        self.assertIn("type: dummy", handler)
        self.assertIn("http_code: 200", handler)
        response = handler.split("application/json: '")[1].split("'")[0]
        self.assertEqual(json.loads(response)["code"], "revision_conflict")
        headers = http.split("        headers:")[1].split("        omitEmptyHeaders:")[0]
        self.assertNotIn("*", headers)

    def test_invalid_settings(self):
        for host, key in (("nomads.devs.li", "b" * 64), ("vm.example.org", ""),
                          ("vm.example.org", "a" * 64)):
            with self.subTest(host=host), self.assertRaises(ValueError):
                render(host, "a" * 64, key)


if __name__ == "__main__":
    unittest.main()
