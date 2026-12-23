"""Состав открыток всех версий, включая версии сохраненных поездок."""

import json
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "backend/internal/catalog/data"
PUBLIC = ROOT / "frontend/public"


class PostcardFilesTest(unittest.TestCase):
    def test_postcard_files_match_all_versions(self):
        referenced = {
            point["postcard"]["imagePath"]
            for version in DATA.glob("*.json")
            for route in json.loads(version.read_text(encoding="utf-8"))["routes"]
            for point in route["points"]
        }
        published = {
            "/" + path.relative_to(PUBLIC).as_posix()
            for path in (PUBLIC / "postcards").rglob("*")
            if path.is_file()
        }
        self.assertSetEqual(published, referenced)


if __name__ == "__main__":
    unittest.main()
