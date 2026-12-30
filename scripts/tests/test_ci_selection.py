import copy
import importlib.util
import json
import os
import subprocess
import tempfile
import textwrap
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("ci_build", ROOT / "scripts/build.py")
build = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(build)


class CiSelectionTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.variants = build._collect_variants(idf_version=(6, 1, 0))
        cls.manifest = json.loads(build._CI_REPRESENTATIVE_VARIANTS.read_text())

    def load_manifest(self, manifest):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "representatives.json"
            path.write_text(json.dumps(manifest))
            return build._load_representative_variants(self.variants, path)

    def test_reviewed_list_has_18_builds_and_all_chip_targets(self):
        selected = self.load_manifest(self.manifest)
        self.assertEqual(len(selected), 18)
        self.assertEqual(
            {item["target"] for item in selected},
            {item["target"] for item in self.variants},
        )
        self.assertEqual(
            len({item.get("ci_name", item["full_name"]) for item in selected}),
            len(selected),
        )

    def test_common_paths_select_only_the_reviewed_list(self):
        expected = self.load_manifest(self.manifest)
        for path in (
            "main/application.cc", "main/boards/common/board.cc",
            "main/Kconfig.projbuild", "main/CMakeLists.txt", "main/idf_component.yml",
            "CMakeLists.txt", "sdkconfig.defaults.esp32p4", "dependencies.lock",
            ".github/workflows/build.yml", "scripts/ci/representative-variants.json",
            "scripts/build.py", "partitions/v2/16m.csv",
        ):
            with self.subTest(path=path):
                self.assertEqual(
                    build._select_variants_for_changes(self.variants, [path]), expected
                )

    def test_board_only_includes_all_its_variants(self):
        board = "waveshare/esp32-p4-wifi6-touch-lcd"
        selected = build._select_variants_for_changes(
            self.variants, [f"main/boards/{board}/config.h"]
        )
        self.assertEqual(selected, [v for v in self.variants if v["board"] == board])
        self.assertGreater(len(selected), 1)

    def test_mixed_changes_preserve_nonrepresentative_boards_in_either_order(self):
        paths = ["main/application.cc", "main/boards/otto-robot/config.h"]
        for changes in (paths, list(reversed(paths))):
            with self.subTest(changes=changes):
                selected = build._select_variants_for_changes(self.variants, changes)
                self.assertEqual(len(selected), 19)
                self.assertIn("otto-robot", {v["board"] for v in selected})

    def test_representative_board_changes_do_not_duplicate_default_build(self):
        selected = build._select_variants_for_changes(
            self.variants,
            ["main/application.cc", "main/boards/bread-compact-wifi/config.h"],
        )
        self.assertEqual(len(selected), 19)
        self.assertEqual(
            sorted(v["name"] for v in selected if v["board"] == "bread-compact-wifi"),
            ["bread-compact-wifi", "bread-compact-wifi-128x64"],
        )

    def test_ethernet_does_not_replace_changed_boards_wifi_variants(self):
        selected = build._select_variants_for_changes(
            self.variants,
            ["main/application.cc", "main/boards/waveshare/esp32-p4-nano/config.h"],
        )
        nano = [v for v in selected if v["board"] == "waveshare/esp32-p4-nano"]
        self.assertEqual(len(nano), 3)
        self.assertEqual(sum(bool(v.get("ci_build_options")) for v in nano), 1)
        self.assertEqual(len({v.get("ci_name", v["full_name"]) for v in nano}), 3)

    def test_full_selection_includes_every_default_and_ethernet(self):
        paths = ["main/application.cc"] + [
            f"main/boards/{board}/config.json"
            for board in {v["board"] for v in self.variants}
        ]
        selected = build._select_variants_for_changes(self.variants, paths)
        self.assertEqual(len(selected), len(self.variants) + 1)
        self.assertEqual(
            {(v["board"], v["name"]) for v in selected if not v.get("ci_build_options")},
            {(v["board"], v["name"]) for v in self.variants},
        )

    def test_docs_only_and_empty_changes_skip_firmware(self):
        for paths in ([], ["README.md", "docs/custom-board.md"]):
            self.assertEqual(build._select_variants_for_changes(self.variants, paths), [])

    def test_missing_duplicate_and_invalid_option_entries_fail(self):
        invalid = copy.deepcopy(self.manifest)
        invalid["variants"][0]["name"] = "removed-variant"
        with self.assertRaisesRegex(ValueError, "unavailable"):
            self.load_manifest(invalid)
        invalid = copy.deepcopy(self.manifest)
        invalid["variants"].append(invalid["variants"][0])
        with self.assertRaisesRegex(ValueError, "duplicate"):
            self.load_manifest(invalid)
        invalid = copy.deepcopy(self.manifest)
        invalid["variants"][0]["build_options"] = {"network_type": "ethernet"}
        with self.assertRaisesRegex(ValueError, "Unsupported build option"):
            self.load_manifest(invalid)
        invalid = copy.deepcopy(self.manifest)
        invalid["variants"][-1]["build_options"] = {"network_type": "typo"}
        with self.assertRaisesRegex(ValueError, "must be one of"):
            self.load_manifest(invalid)

    def test_ethernet_option_is_scoped_and_emits_mutually_exclusive_config(self):
        supported = [
            v for v in self.variants
            if any(d["key"] == "network_type" for d in v["build_options"])
        ]
        self.assertEqual({v["board"] for v in supported}, {"waveshare/esp32-p4-nano"})
        for variant in supported:
            definitions = variant["build_options"]
            self.assertEqual(build._normalize_build_options(definitions, {})["network_type"], "wifi")
            for selected in ("wifi", "ethernet"):
                options = build._normalize_build_options(definitions, {"network_type": selected})
                fragment = build._build_options_sdkconfig(definitions, options, {})
                self.assertIn(f"CONFIG_XIAOZHI_NETWORK_WIFI={'y' if selected == 'wifi' else 'n'}", fragment)
                self.assertIn(f"CONFIG_XIAOZHI_NETWORK_ETHERNET={'y' if selected == 'ethernet' else 'n'}", fragment)


class WorkflowSelectTests(unittest.TestCase):
    """The fork always builds exactly the Vasiliy board variant."""

    QUANDONG = {"board": "quandong/esp32-s3-spi-2.8", "name": "quandong-s3-dev"}

    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        (self.root / "scripts").mkdir()
        workflow = (ROOT / ".github/workflows/build.yml").read_text()
        select = workflow.split("name: Select the Vasiliy board variant", 1)[1]
        self.script = textwrap.dedent(select.split("        run: |\n", 1)[1].split("\n  build:", 1)[0])

    def stub_selector(self, payload):
        # Stub build.py: ignore its arguments and echo a canned payload.
        (self.root / "scripts/build.py").write_text(
            "import json, sys\n"
            f"json.dump({payload!r}, sys.stdout)\n"
        )

    def run_select(self):
        output = self.root / "github-output"
        env = dict(os.environ)
        env.update({"GITHUB_OUTPUT": str(output), "RUNNER_TEMP": str(self.root)})
        result = subprocess.run(
            ["bash", "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", self.script],
            cwd=self.root, env=env, capture_output=True, text=True,
        )
        return result, output

    def test_select_keeps_only_the_vasiliy_variant(self):
        self.stub_selector([self.QUANDONG, {"board": "other/esp32-s3", "name": "decoy"}])
        result, output = self.run_select()
        self.assertEqual(result.returncode, 0, result.stderr)
        variants = json.loads(output.read_text().removeprefix("variants="))
        self.assertEqual(variants, [self.QUANDONG])

    def test_select_fails_without_exactly_one_vasiliy_variant(self):
        payloads = (
            [],
            [{"board": "other/esp32-s3", "name": "decoy"}],
            [self.QUANDONG, dict(self.QUANDONG)],
        )
        for payload in payloads:
            with self.subTest(payload=payload):
                self.stub_selector(payload)
                output = self.root / "github-output"
                if output.exists():
                    output.unlink()
                result, _ = self.run_select()
                self.assertNotEqual(result.returncode, 0)


if __name__ == "__main__":
    unittest.main()
