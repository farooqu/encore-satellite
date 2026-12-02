"""The experimental payload cannot be mistaken for a release kernel."""
from pathlib import Path
import struct
import subprocess
import tempfile
import unittest

from arm64_probe import image_header, native_elf
from package import arm_elf, validate_kernel

HERE = Path(__file__).resolve().parent


def patch_source(name, new=True):
    """Read source excerpts carried by a patch, without diff metadata."""
    return "\n".join(line[1:] for line in (HERE / name).read_text().splitlines()
                     if line.startswith((" ", "+" if new else "-"))
                     and not line.startswith(("+++", "---")))


class RecoveryTest(unittest.TestCase):
    def test_optional_diagnostics_do_not_block_reset(self):
        # Compile the production worker and breadcrumb functions, not a second
        # implementation of their policy. All three are complete patch hunks.
        source = patch_source("btm-recovery-log.patch")
        functions = []
        for start in ("static VOID stp_dbg_log_assert_signature(",
                      "VOID stp_dbg_log_host_assert(",
                      "static INT32 stp_btm_run_dump_recovery("):
            functions.append(start + source.split(start, 1)[1].split("\n}", 1)[0] + "\n}")
        self.run_host_test("test_btm_recovery.c", {
            "btm_recovery_under_test.h": "\n".join(functions)})

    def run_host_test(self, harness, headers, args=(), expected=0):
        backup = HERE.parents[2] / ".amp/in/orb-backup"
        backup.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=backup) as tmp:
            build = Path(tmp)
            for name, source in headers.items():
                (build / name).write_text(source + "\n")
            exe = build / "host-test"
            subprocess.run(["cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-I", tmp,
                            str(HERE / harness), "-o", str(exe)], check=True)
            result = subprocess.run([str(exe), *args], capture_output=True, text=True, timeout=5)
            self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
            return result.stdout

    def test_dump_and_trace_copy_contract(self):
        # Replay the old and fixed production copy blocks against a synthetic
        # device mapping. Ordinary memcpy is rejected, never executed on I/O.
        for new in (False, True):
            source = patch_source("btm-reset-fallback.patch", new)
            dump_start = "\t\t\tdump_offset =" if new else "\t\t\tdump_vir_addr ="
            trace_start = "trace_offset =" if new else "dump_vir_addr ="
            dump = source.split(dump_start, 1)[1].split("_stp_dump_emi_dump_buffer", 1)[0]
            trace = source.split("/* buffer_len = buffer_idx - buffer_start; */", 1)[1]
            trace = trace.split(trace_start, 1)[1].split("/*moving paged trace", 1)[0]
            # The dump copy lives inside a larger #if block outside this excerpt.
            headers = {"btm_dump_copy_under_test.h": (dump_start + dump).replace("#if 1\n", ""),
                       "btm_trace_copy_under_test.h": trace_start + trace}
            with self.subTest(variant="fixed" if new else "old"):
                output = self.run_host_test("test_btm_copy.c", headers,
                                            args=() if new else ("old",), expected=0 if new else 1)
                if not new:
                    self.assertEqual(output, "dump: ordinary copy rejected\ntrace: ordinary copy rejected\n")


class PayloadTest(unittest.TestCase):
    def test_native_kernel_supports_dhcp_renewal(self):
        # Initial DHCP uses AF_PACKET, but renewal needs SO_BINDTODEVICE.
        # Without NETDEVICES Linux returns ENOPROTOOPT and udhcpc exits.
        # arm64_probe checks every enabled fragment option after olddefconfig.
        config = (HERE / "arm64-probe.fragment").read_text().splitlines()
        self.assertIn("CONFIG_NETDEVICES=y", config)

    def test_arm64_probe_requires_native_bounded_4k_image(self):
        image = bytearray(97)
        image[56:60] = b"ARM\x64"
        struct.pack_into("<3Q", image, 8, 0x80000, 0x300000, 10)
        self.assertEqual(image_header(image), {
            "text_offset": 0x80000, "image_size": 0x300000,
            "flags": 10, "alignment": 0x200000})
        for size, flags in ((0, 10), (96, 10), (0x300000, 11), (0x300000, 12)):
            invalid = bytearray(image)
            struct.pack_into("<2Q", invalid, 16, size, flags)
            with self.subTest(size=size, flags=flags), self.assertRaises(ValueError):
                image_header(invalid)
        for invalid in (image[:63], b"\x1f\x8b" + image, bytes(97)):
            with self.assertRaises(ValueError):
                image_header(invalid)
        # The public release validator must not accept an ARM64 probe payload.
        with self.assertRaises(ValueError):
            validate_kernel(image)

    def test_native_helpers_do_not_relax_arm32_release_elf_contract(self):
        elf = bytearray(120)
        elf[:6] = b"\x7fELF\x02\x01"
        struct.pack_into("<H", elf, 18, 183)
        struct.pack_into("<Q", elf, 32, 64)
        struct.pack_into("<HH", elf, 54, 56, 1)
        struct.pack_into("<I", elf, 64, 1)  # PT_LOAD, no dynamic interpreter.
        native_elf(elf, static=True)
        with self.assertRaises(ValueError):
            arm_elf(elf, static=True)
        struct.pack_into("<I", elf, 64, 3)  # PT_INTERP must be rejected.
        with self.assertRaises(ValueError):
            native_elf(elf, static=True)
        native_elf(elf)
        for data in (elf[:63], elf[:100]):
            with self.assertRaises(ValueError):
                native_elf(data, static=True)


if __name__ == "__main__":
    unittest.main()
