# /// script
# requires-python = ">=3.10"
# dependencies = ["PyYAML==6.0.3", "jsonschema==4.25.1"]
# ///
"""Проверка общих данных без запуска Go, React и MySQL."""

from copy import deepcopy
from datetime import date
import json
from pathlib import Path
from decimal import Decimal
import unittest

from jsonschema import Draft4Validator, FormatChecker, ValidationError
import yaml
from jsonschema.validators import extend


ROOT = Path(__file__).resolve().parent
SPEC = yaml.safe_load((ROOT / "openapi.yaml").read_text(encoding="utf-8"))
API = "/api/v1/adventure"
GET = SPEC["paths"][API]["get"]
PUT = SPEC["paths"][API + "/search"]["put"]
REVEAL = SPEC["paths"][API + "/reveal"]["post"]
START = SPEC["paths"][API + "/start"]["post"]["responses"]["200"]


def media(body):
    if "$ref" in body:
        body = SPEC["components"]["responses"][body["$ref"].split("/")[-1]]
    return body["content"]["application/json"]


def fixture(body, name):
    path = ROOT / media(body)["examples"][name]["externalValue"]
    return json.loads(path.read_text(encoding="utf-8"))


def exact_multiple(validator, divisor, value, schema):
    # Деление float на 0.01 может давать дробный остаток у целого числа копеек.
    if validator.is_type(value, "number"):
        yield from Draft4Validator.VALIDATORS["multipleOf"](
            validator, Decimal(str(divisor)), Decimal(str(value)), schema)


ContractValidator = extend(Draft4Validator, {"multipleOf": exact_multiple})


def validate(body, value):
    # Используемые ограничения OpenAPI 3.0 совместимы с JSON Schema Draft 4.
    schema = {"components": SPEC["components"], **media(body)["schema"]}
    ContractValidator(schema, format_checker=FormatChecker()).validate(value)


def state(name):
    return fixture(GET["responses"]["200"], name)


def check_state(value):
    validate(GET["responses"]["200"], value)
    if value["stage"] == "offers":
        cities = value["dictionaries"]["cities"]
        forbidden = {city[key].casefold() for city in cities for key in ("id", "label")}
        for offer in value["offers"]:
            price = offer["priceRub"]
            if isinstance(price, str) and not "70368744177664.00" <= price <= "90071992547409.91":
                raise ValueError("Строковая цена вне диапазона точных сумм")
            for text in (offer["offerId"], offer["atmosphere"], *offer["hints"]):
                if any(token in text.casefold() for token in forbidden):
                    raise ValueError("Код или название города в конверте")
    if "route" not in value:
        return
    points = value["route"]["points"]
    ids = [p["pointId"] for p in points]
    if len(set(ids)) != len(ids):
        raise ValueError("Повтор точки маршрута")
    earned = []
    for index, point in enumerate(points):
        if ("task" in point) != (index < value["position"]):
            raise ValueError("Содержимое точки не соответствует позиции")
        if "task" in point:
            task = point["task"]
            options = task["options"]
            if len({option["id"] for option in options}) != len(options):
                raise ValueError("Повтор ID варианта в задании")
            if (task["attempts"] == 0) != (task["result"] == "unanswered"):
                raise ValueError("Результат не соответствует числу попыток")
            if task["result"] == "correct":
                earned.append(point["pointId"])
    if [card["pointId"] for card in value["passport"]] != earned:
        raise ValueError("Паспорт не соответствует решенным заданиям")
    if "summary" in value and value["summary"] != dict(visitedPointIds=ids, completedCount=len(earned)):
        raise ValueError("Итог не соответствует прохождению")


class Contract(unittest.TestCase):
    def test_generation(self):
        header = GET["responses"]["200"]["headers"]["X-Adventure-Generation"]
        parameter = SPEC["components"]["parameters"]["Generation"]
        self.assertTrue(header["required"])
        self.assertEqual(parameter["name"], "X-Adventure-Generation")
        self.assertEqual(parameter["in"], "header")
        self.assertTrue(parameter["required"])
        self.assertEqual(parameter["schema"], header["schema"])
        for path, operations in SPEC["paths"].items():
            for method in ("put", "post"):
                if method in operations:
                    with self.subTest(path=path):
                        self.assertIn({"$ref": "#/components/parameters/Generation"}, operations[method]["parameters"])
                        self.assertIn("409", operations[method]["responses"])

    def test_states(self):
        for name, command in [
            ("form", "restart"), ("revealed", "reveal"),
            ("travelling", "advance"), ("finished", "finish"),
            *((f"offers-{n}", "search") for n in range(4)),
        ]:
            with self.subTest(name=name):
                value = state(name)
                check_state(value)
                self.assertEqual(value["stage"], name.split("-")[0])
                method = "put" if command == "search" else "post"
                operation = SPEC["paths"][API + "/" + command][method]
                validate(operation["responses"]["200"], value)

        with self.subTest(command="start"):
            started = fixture(START, "started")
            check_state(started)
            validate(START, started)
            trip = state("travelling")
            for bad in [
                trip, dict(started, position=1), dict(started, passport=trip["passport"]),
                dict(started, route=trip["route"]), state("revealed"),
            ]:
                with self.assertRaises(ValidationError):
                    validate(START, bad)
            for command in ("advance", "answer"):
                response = SPEC["paths"][API + "/" + command]["post"]["responses"]["200"]
                validate(response, trip)
                with self.assertRaises(ValidationError):
                    validate(response, started)

        for index, point in enumerate(state("finished")["route"]["points"]):
            trip = state("finished")
            task = trip["route"]["points"][index]["task"]
            with self.subTest(point=point["pointId"], duplicate_option=task["type"]):
                task["options"][1]["id"] = task["options"][0]["id"]
                with self.assertRaisesRegex(ValueError, "Повтор ID"):
                    check_state(trip)

    def test_search(self):
        form = state("form")
        dictionaries = form["dictionaries"]

        def ids(key):
            result = {item["id"] for item in dictionaries[key]}
            self.assertEqual(len(result), len(dictionaries[key]))
            return result

        cities, moods, transports = ids("cities"), ids("moods"), ids("transports")
        self.assertLessEqual(set(dictionaries["originCityIds"]), cities)
        demo = fixture(PUT["requestBody"], "search")
        for field in ("dateFrom", "dateTo"):
            with self.assertRaises(ValidationError):
                validate(PUT["requestBody"], {**demo, field: "0000-12-24"})
        for field in ("durationDays", "budgetRub", "adults", "children", "maxTravelMinutes"):
            validate(PUT["requestBody"], {**demo, field: 2**53 - 1})
            with self.assertRaises(ValidationError):
                validate(PUT["requestBody"], {**demo, field: 2**53})
        self.assertEqual(demo, dict(state("offers-3")["search"], revision=form["revision"]))
        self.assertEqual(state("offers-3")["revision"], demo["revision"] + 1)
        for count in range(4):
            value = state(f"offers-{count}")
            check_state(value)
            self.assertEqual(value["dictionaries"], dictionaries)
            search = value["search"]
            validate(PUT["requestBody"], dict(search, revision=value["revision"] - 1))
            self.assertIn(search["originCityId"], dictionaries["originCityIds"])
            self.assertLessEqual(set(search["excludedCityIds"] + search["visitedCityIds"]), cities)
            self.assertIn(search["mood"], moods)
            self.assertIn(search["transport"], transports)
            window = date.fromisoformat(search["dateTo"]) - date.fromisoformat(search["dateFrom"])
            self.assertLessEqual(search["durationDays"], window.days + 1)
            offers = value["offers"]
            self.assertEqual(len(offers), count)
            self.assertEqual(len({o["offerId"] for o in offers}), count)
            for offer in offers:
                self.assertLessEqual(Decimal(str(offer["priceRub"])), search["budgetRub"])
                self.assertLessEqual(offer["travelMinutes"], search["maxTravelMinutes"])

    def test_exact_prices(self):
        page = state("offers-1")
        page["search"]["budgetRub"] = 90071992547410
        for price in [0, 0.01, 2.55, 35184372088832.02, "70368744177664.00", "90071992547409.90", "90071992547409.91"]:
            page["offers"][0]["priceRub"] = price
            check_state(page)
        for price in [-1, 1.005, 2**46, "5999", "70368744177663.99", "90071992547409.92"]:
            page["offers"][0]["priceRub"] = price
            with self.subTest(price=price), self.assertRaises((ValueError, ValidationError)):
                check_state(page)

    def test_restore_empty_offers(self):
        restored = state("offers-0")
        retry = dict(restored["search"], revision=restored["revision"])
        retry["budgetRub"] += 1
        validate(PUT["requestBody"], retry)
        updated = state("offers-1")
        self.assertEqual(updated["revision"], retry.pop("revision") + 1)
        self.assertEqual(updated["search"], retry)
        self.assertEqual(updated["offers"][0]["priceRub"], retry["budgetRub"])

    def test_same_trip(self):
        revealed, travelling, finished = map(state, ["revealed", "travelling", "finished"])
        offers = state("offers-3")
        request = fixture(REVEAL["requestBody"], "reveal")
        validate(REVEAL["requestBody"], request)
        self.assertEqual(request["revision"], offers["revision"])
        self.assertEqual(request["offerId"], offers["offers"][0]["offerId"])
        self.assertEqual(fixture(REVEAL["responses"]["200"], "revealed"), revealed)
        self.assertEqual(revealed["revision"], request["revision"] + 1)
        self.assertEqual(revealed["route"]["destination"], "Ярославль")
        self.assertEqual(fixture(START, "started"),
                         dict(revealed, stage="travelling", revision=revealed["revision"] + 1))
        for value in travelling, finished:
            route = deepcopy(value["route"])
            for point in route["points"]:
                point.pop("story", None)
                point.pop("task", None)
            self.assertEqual(route, revealed["route"])
        points = finished["route"]["points"]
        self.assertEqual(points[:travelling["position"]], travelling["route"]["points"][:travelling["position"]])
        self.assertEqual({p["task"]["type"] for p in points}, {"single", "multiple", "order"})
        self.assertTrue(0 < len(finished["passport"]) < 5)

    def test_errors(self):
        for name in ["401", "409-revision", "409-action", "422", "503"]:
            body = PUT["responses"][name[:3]]
            error = fixture(body, name)
            validate(body, error)
            with self.assertRaises(ValidationError):
                validate(body, dict(error, code="unavailable" if name != "503" else "validation_error"))

    def test_reject_leaks(self):
        for field in ("offerId", "atmosphere", "hints"):
            for token in ("YaroSlavl", "ярославль"):
                with self.subTest(field=field, token=token):
                    value = state("offers-3")
                    offer = value["offers"][0]
                    if field == "hints":
                        offer[field][-1] += " " + token
                    else:
                        offer[field] += token
                    with self.assertRaisesRegex(ValueError, "города"):
                        check_state(value)

        trip = state("travelling")
        points = trip["route"]["points"]
        points[3].update(story=points[0]["story"], task=points[0]["task"])
        with self.assertRaisesRegex(ValueError, "позиции"):
            check_state(trip)
        leaked = state("finished")
        leaked["route"]["points"][0]["task"]["answerIds"] = ["a"]
        for bad in [
            leaked,
            dict(state("offers-3"), route=state("revealed")["route"]),
            dict(state("travelling"), summary=state("finished")["summary"]),
            dict(state("form"), route=None),
            dict(state("offers-0"), search=None),
            dict(state("offers-0"), search=dict(state("offers-0")["search"], revision=0)),
        ]:
            with self.subTest(stage=bad["stage"]), self.assertRaises(ValidationError):
                check_state(bad)


if __name__ == "__main__":
    unittest.main()
