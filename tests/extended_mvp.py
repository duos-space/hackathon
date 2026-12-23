"""Приемка #66 на одноразовом локальном образе с демокаталогом."""

import json
import os
import unittest
from http.client import HTTPConnection
from pathlib import Path


API = "/api/v1/adventure"
SEARCH = json.loads((Path(__file__).parents[1] / "docs/api/fixtures/search.json").read_text("utf-8"))
ROUTES = [("Ярославль", 9000, "p"), ("Тула", 6000, "t"), ("Владимир", 12000, "v")]


class LocalTrip(unittest.TestCase):
    def new_session(self):
        self.port = int(os.environ["PORT"])
        self.headers = {"Origin": f"http://127.0.0.1:{self.port}", "Content-Type": "application/json"}
        return self.request("GET", API)

    def request(self, method, path, payload=None, expected=200):
        connection = HTTPConnection("127.0.0.1", self.port, timeout=10)
        try:
            connection.request(method, path, None if payload is None else json.dumps(payload), self.headers)
            response = connection.getresponse()
            self.assertEqual(response.status, expected, f"{method} {path} вернул HTTP {response.status}")
            if "Cookie" not in self.headers and path == API:
                cookie = response.getheader("Set-Cookie", "")
                generation = response.getheader("X-Adventure-Generation")
                self.assertTrue(cookie.startswith("adventure_session=") and generation, "Нет гостевой сессии")
                self.headers["Cookie"] = cookie.split(";", 1)[0]
                self.headers["X-Adventure-Generation"] = generation
            return json.load(response)
        finally:
            connection.close()

    def reveal(self, index):
        form = self.new_session()
        self.assertEqual(form["dictionaries"]["catalogVersion"], "demo-v1")
        self.assertEqual((form["stage"], form["revision"]), ("form", 0))
        result = self.request("PUT", API + "/search", SEARCH)
        offers = result["offers"]
        self.assertEqual([item["priceRub"] for item in offers], [price for _, price, _ in ROUTES])
        self.assertEqual(len({item["offerId"] for item in offers}), 3)
        self.assertNotIn("route", result)
        for city, _, _ in ROUTES:
            self.assertNotIn(city, json.dumps(offers, ensure_ascii=False))
        self.assertEqual(self.request("GET", API), result)
        command = {"revision": result["revision"], "offerId": offers[index]["offerId"]}
        trip = self.request("POST", API + "/reveal", command)
        city, _, prefix = ROUTES[index]
        self.assertEqual((trip["stage"], trip["revision"], trip["position"]), ("revealed", 2, 0))
        self.assertEqual(trip["route"]["destination"], city)
        points = trip["route"]["points"]
        self.assertEqual([p["pointId"] for p in points], [f"{prefix}{i}" for i in range(1, 6)])
        for point in points:
            self.assertFalse({"story", "task", "postcard"} & point.keys())
        self.assertEqual(trip["passport"], [])
        self.assertEqual(self.request("GET", API), trip)
        return trip


class Selection(LocalTrip):
    """TC-08, TC-21. Общая часть игрового и расширенного сценариев."""

    def test_all_envelopes(self):
        for index, (city, _, _) in enumerate(ROUTES):
            with self.subTest(city=city):
                self.reveal(index)

    def test_budget(self):
        self.new_session()
        for revision, (budget, prices) in enumerate([(5999, []), (6000, [6000]), (11999, [9000, 6000])]):
            with self.subTest(budget=budget):
                query = dict(SEARCH, revision=revision, budgetRub=budget)
                result = self.request("PUT", API + "/search", query)
                self.assertEqual([item["priceRub"] for item in result["offers"]], prices)
                self.assertEqual(self.request("GET", API), result)


class Boarding(LocalTrip):
    """TC-14, TC-19. Обязательные условия допуска расширенного MVP."""

    def test_guest_has_no_account(self):
        self.new_session()
        self.request("GET", "/api/v1/session", expected=401)

    def test_guest_without_order_cannot_start(self):
        for index, (city, _, _) in enumerate(ROUTES):
            with self.subTest(city=city):
                trip = self.reveal(index)
                with self.subTest(check="status"):
                    self.request("POST", API + "/start", {"revision": trip["revision"]}, expected=401)
                restored = self.request("GET", API)
                self.assertEqual((restored["stage"], restored["revision"]), ("revealed", trip["revision"]))
                self.assertEqual(restored, trip)


if __name__ == "__main__":
    unittest.main()
