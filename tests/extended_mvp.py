"""Приемка #66 на одноразовом локальном образе с демокаталогом."""

import json
import os
import re
import secrets
import unittest
from http.client import HTTPConnection
from http.cookiejar import CookieJar
from pathlib import Path
from unittest.mock import patch
from urllib.request import Request


API = "/api/v1/adventure"
FIXTURES = Path(__file__).parents[1] / "docs/api/fixtures"
SEARCH = json.loads((FIXTURES / "search.json").read_text("utf-8"))
DICTIONARIES = json.loads((FIXTURES / "form.json").read_text("utf-8"))["dictionaries"]
ROUTES = [("Ярославль", 9000, "p"), ("Тула", 6000, "t"), ("Владимир", 12000, "v")]


class LocalTrip(unittest.TestCase):
    def new_session(self):
        self.port = int(os.environ["PORT"])
        self.origin = f"http://127.0.0.1:{self.port}"
        self.cookies = CookieJar()
        self.generation = None
        return self.request("GET", API)

    def request(self, method, path, payload=None, expected=200, *, key=None):
        request = Request(self.origin + path, method=method)
        request.add_header("Origin", self.origin)
        if key is not None:
            request.add_header("Idempotency-Key", key)
        if payload is not None:
            request.add_header("Content-Type", "application/json")
        if payload is not None or path.startswith(API + "/itinerary?"):
            request.add_header("X-Adventure-Generation", self.generation)
        self.cookies.add_cookie_header(request)
        connection = HTTPConnection("127.0.0.1", self.port, timeout=10)
        try:
            body = None if payload is None else json.dumps(payload)
            connection.request(method, path, body, dict(request.header_items()))
            response = connection.getresponse()
            self.cookies.extract_cookies(response, request)
            self.assertEqual(response.status, expected, f"{method} {path} вернул HTTP {response.status}")
            if method == "GET" and path == API:
                generation = response.getheader("X-Adventure-Generation")
                created = response.getheader("X-Adventure-Session-Created")
                if self.generation is None:
                    self.assertEqual(created, "true")
                    self.assertTrue(any(c.name == "adventure_session" for c in self.cookies))
                    self.assertTrue(re.fullmatch(r"[A-Za-z0-9_-]{43}", generation or ""),
                                    "Некорректное поколение гостевой сессии")
                    self.generation = generation
                else:
                    self.assertIsNone(created, "При восстановлении создана новая сессия")
                    self.assertTrue(generation == self.generation, "Сменилось поколение сессии")
            return json.load(response)
        finally:
            connection.close()

    def search(self, query, prices):
        result = self.request("PUT", API + "/search", query)
        offers = result["offers"]
        self.assertEqual([item["priceRub"] for item in offers], prices)
        self.assertEqual(len({item["offerId"] for item in offers}), len(prices))
        self.assertEqual(set(result), {"revision", "stage", "position", "offers", "passport", "dictionaries", "search"})
        self.assertEqual((result["stage"], result["revision"]), ("offers", query["revision"] + 1))
        self.assertEqual(result["dictionaries"], DICTIONARIES)
        self.assertEqual(result["search"], {k: v for k, v in query.items() if k != "revision"})
        self.assertEqual(result["passport"], [])
        # На демоданных меняется только непрозрачный идентификатор конверта.
        expected = json.loads((FIXTURES / f"offers-{len(prices)}.json").read_text("utf-8"))["offers"]
        forbidden = {city[key].casefold() for city in DICTIONARIES["cities"] for key in ("id", "label")}
        for offer, reference in zip(offers, expected, strict=True):
            self.assertRegex(offer["offerId"], r"^[a-zA-Z0-9_-]+$")
            self.assertFalse(any(token in offer["offerId"].casefold() for token in forbidden), "Город в offerId")
            self.assertEqual(offer, dict(reference, offerId=offer["offerId"]))
        self.assertEqual(self.request("GET", API), result)
        return result

    def reveal(self, index):
        form = self.new_session()
        self.assertEqual(form["dictionaries"], DICTIONARIES)
        self.assertEqual((form["stage"], form["revision"]), ("form", 0))
        result = self.search(SEARCH, [price for _, price, _ in ROUTES])
        command = {"revision": result["revision"], "offerId": result["offers"][index]["offerId"]}
        trip = self.request("POST", API + "/reveal", command)
        city, _, prefix = ROUTES[index]
        self.assertEqual((trip["stage"], trip["revision"], trip["position"]), ("revealed", 2, 0))
        self.assertEqual(trip["route"]["destination"], city)
        points = trip["route"]["points"]
        self.assertEqual([p["pointId"] for p in points], [f"{prefix}{i}" for i in range(1, 6)])
        for point in points:
            self.assertEqual(set(point), {"pointId", "name", "x", "y"})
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
                self.search(query, prices)


class Boarding(LocalTrip):
    """TC-14, TC-19. Расширенный MVP с подключенным симулятором поставщика."""

    def test_guest_has_no_account(self):
        self.new_session()
        error = self.request("GET", "/api/v1/session", expected=401)
        self.assertEqual(error["code"], "login_required")

    def test_start_without_game_cookie(self):
        for index, (city, _, _) in enumerate(ROUTES):
            with self.subTest(city=city):
                trip = self.reveal(index)
                with patch.object(self, "cookies", CookieJar()):
                    error = self.request("POST", API + "/start", {"revision": trip["revision"]}, expected=401)
                    self.assertEqual(error["code"], "session_required")
                self.assertEqual(self.request("GET", API), trip)

    def assert_start_blocked(self, trip):
        with self.subTest(check="status"):
            error = self.request("POST", API + "/start", {"revision": trip["revision"]}, expected=409)
            self.assertEqual(error["code"], "action_unavailable")
        with self.subTest(check="adventure"):
            restored = self.request("GET", API)
            self.assertEqual((restored["stage"], restored["revision"]), ("revealed", trip["revision"]))
            self.assertEqual(restored, trip)

    def test_guest_without_order_cannot_start(self):
        for index, (city, _, _) in enumerate(ROUTES):
            with self.subTest(city=city):
                self.assert_start_blocked(self.reveal(index))

    def owner_trip(self, index, price):
        trip = self.reveal(index)
        itinerary = API + "/itinerary?revision=" + str(trip["revision"])
        plan = self.request("GET", itinerary)
        self.assertEqual(plan["totalKopecks"], price * 100)
        owner = self.request("POST", "/api/v1/accounts", {
            "login": "demo-" + secrets.token_hex(12),
            "password": secrets.token_urlsafe(24),
            "guestRevision": trip["revision"],
        })
        session = self.request("GET", "/api/v1/session")
        self.assertEqual(session["accountId"], owner["accountId"])
        path = "/api/v1/trips/" + owner["tripId"]
        saved = self.request("GET", path)
        self.assertEqual(saved["tripId"], owner["tripId"])
        self.assertEqual(saved["adventure"], trip)
        self.assertEqual(saved["itinerary"], plan)
        self.assertEqual(self.request("GET", itinerary), plan)
        self.assertNotIn("orderId", saved)
        return path, saved

    def test_owner_without_order_cannot_start(self):
        for index, (city, price, _) in enumerate(ROUTES):
            with self.subTest(city=city):
                path, saved = self.owner_trip(index, price)
                self.assert_start_blocked(saved["adventure"])
                restored = self.request("GET", path)
                self.assertNotIn("orderId", restored)
                self.assertEqual(restored["adventure"], saved["adventure"])

    def test_draft_cannot_start(self):
        for index, (city, price, _) in enumerate(ROUTES):
            with self.subTest(city=city):
                path, saved = self.owner_trip(index, price)
                trip = saved["adventure"]
                choice = {"revision": trip["revision"], "routeVersion": saved["routeVersion"]}
                orders = path + "/orders"
                missing = self.request("POST", orders, dict(choice, mode="prepaid"), expected=409, key="prepaid")
                self.assertEqual(missing["code"], "demo_order_missing")
                self.assertNotIn("orderId", self.request("GET", path))
                draft = self.request("POST", orders, dict(choice, mode="checkout"), key="draft")
                self.assertEqual(draft["status"], "draft")
                self.assertEqual(draft["quote"]["totalKopecks"], price * 100)
                self.assert_start_blocked(trip)
                restored = self.request("GET", path)
                self.assertEqual(restored["orderId"], draft["orderId"])
                self.assertEqual(restored["adventure"], trip)
                self.assertEqual(self.request("GET", "/api/v1/orders/" + draft["orderId"]), draft)


if __name__ == "__main__":
    unittest.main()
