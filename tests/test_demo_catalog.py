"""Автономная сверка текущей версии и каталога из контракта с локальными открытками."""

import json
import unittest
import xml.etree.ElementTree as ET
from pathlib import Path
from urllib.parse import urlsplit


ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "backend/internal/catalog/data"
PUBLIC = ROOT / "frontend/public"
FIXTURES = ROOT / "docs/api/fixtures"


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


class DemoCatalogTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.form = read_json(FIXTURES / "form.json")["dictionaries"]
        cls.data = read_json(DATA / f'{cls.form["catalogVersion"]}.json')

    def test_current_version(self):
        current = (DATA / "current.txt").read_text().strip()
        self.assertEqual(current, self.form["catalogVersion"])
        self.assertEqual(read_json(DATA / f"{current}.json")["dictionaries"]["catalogVersion"], current)

    def test_form_and_offers(self):
        form = self.form
        self.assertEqual(self.data["dictionaries"], form)
        search = read_json(FIXTURES / "search.json")
        del search["revision"]
        self.assertEqual(self.data["demo"], search)

        offers = self.data["offers"]
        routes = self.data["routes"]
        self.assertEqual(len({o["id"] for o in offers}), 3)
        self.assertEqual({o["routeId"] for o in offers}, {r["id"] for r in routes})
        self.assertEqual({r["destinationCityId"] for r in routes}, {"yaroslavl", "tula", "vladimir"})
        self.assertEqual({o["mood"] for o in offers}, {m["id"] for m in form["moods"]})
        for offer in offers:
            for key in ("originCityId", "transport", "durationDays"):
                self.assertEqual(offer[key], search[key])
            self.assertLessEqual(offer["dateFrom"], search["dateFrom"])
            self.assertGreaterEqual(offer["dateTo"], search["dateTo"])
            self.assertGreaterEqual(offer["maxAdults"], search["adults"])
            self.assertGreaterEqual(offer["maxChildren"], search["children"])
            self.assertLessEqual(offer["travelMinutes"], search["maxTravelMinutes"])

        for count in range(4):
            fixture = read_json(FIXTURES / f"offers-{count}.json")
            expected = fixture["offers"]
            for envelope in expected:
                del envelope["offerId"]  # Идентификатор назначает сессия.
            actual = []
            for offer in offers:
                price = (offer["adultPriceRub"] * search["adults"]
                         + offer["childPriceRub"] * search["children"])
                if price <= fixture["search"]["budgetRub"]:
                    envelope = {k: offer[k] for k in ("atmosphere", "hints", "travelMinutes")}
                    actual.append(dict(envelope, priceRub=price))
            self.assertEqual(actual, expected)

    def test_envelopes_open_their_destinations(self):
        routes = {route["id"]: route for route in self.data["routes"]}
        cities = {city["id"]: city["label"] for city in self.data["dictionaries"]["cities"]}
        expected = ["yaroslavl", "tula", "vladimir"]
        self.assertEqual(len(self.data["offers"]), len(expected))
        for offer, city_id in zip(self.data["offers"], expected):
            with self.subTest(offer=offer["id"]):
                route = routes[offer["routeId"]]
                self.assertEqual(route["destinationCityId"], city_id)
                self.assertEqual(route["points"][-1]["name"], cities[city_id])

    def test_points_tasks_and_postcards(self):
        point_ids, paths = set(), set()
        for route in self.data["routes"]:
            points = route["points"]
            self.assertEqual(len(points), 5)
            self.assertEqual({p["task"]["type"] for p in points}, {"single", "multiple", "order"})
            for p in points:
                with self.subTest(point=p["pointId"]):
                    self.assertNotIn(p["pointId"], point_ids)
                    point_ids.add(p["pointId"])
                    self.assertTrue(0 <= p["x"] <= 1 and 0 <= p["y"] <= 1)
                    self.assertTrue(p["story"].strip() and urlsplit(p["source"]).hostname)
                    task = p["task"]
                    ids = [option["id"] for option in task["options"]]
                    answer = task["answer"]
                    self.assertEqual(len(ids), len(set(ids)))
                    self.assertEqual(len(answer), len(set(answer)))
                    if task["type"] == "order":
                        self.assertCountEqual(answer, ids)
                        self.assertNotEqual(answer, ids)
                    else:
                        self.assertLess(set(answer), set(ids))
                        if task["type"] == "single":
                            self.assertEqual(len(answer), 1)
                        else:
                            self.assertGreaterEqual(len(answer), 2)

                    card = p["postcard"]
                    path = card["imagePath"]
                    self.assertEqual(path, f'/postcards/{p["pointId"]}.svg')
                    self.assertNotIn(path, paths)
                    paths.add(path)
                    svg = ET.parse(PUBLIC / path.lstrip("/")).getroot()
                    self.assertEqual(svg.tag, "{http://www.w3.org/2000/svg}svg")
                    self.assertEqual(svg.findtext("{*}title"), f'{p["name"]} · {card["title"]}')
                    self.assertIsNone(svg.find(".//{*}script"))
                    self.assertIsNone(svg.find(".//{*}image"))
        self.assertEqual(len(paths), 15)


if __name__ == "__main__":
    unittest.main()
