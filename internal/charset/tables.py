"""Writes tables.gz: one line per encoding, its name, a tab, and the characters of its bytes in order.

Single-byte encodings list bytes 0x80 to 0xFF. Double-byte encodings list those too, then every pair of a first byte
from 0x81 to 0xFE and a second byte from 0x40 to 0xFE. U+FFFD marks bytes without a character. EUC-JP is computed from
Shift_JIS, which has the same characters.
"""

import gzip
import pathlib

NONE = "\ufffd"
PRIVATE = range(0xE000, 0xF900)

# Name on the web, and Python's codecs with the same characters; a later one adds what the first does not have.
SINGLE = {
    "ibm866": "cp866", "koi8-r": "koi8_r", "koi8-u": "koi8_u", "macintosh": "mac_roman", "x-mac-cyrillic": "mac_cyrillic",
    "windows-874": "cp874",
    **{f"windows-{n}": f"cp{n}" for n in range(1250, 1259)},
    **{f"iso-8859-{n}": f"iso8859_{n}" for n in (2, 3, 4, 5, 6, 7, 8, 10, 13, 14, 15, 16)},
}
DOUBLE = {"shift_jis": "cp932", "gb18030": "gb18030", "big5": "cp950 big5hkscs", "euc-kr": "cp949"}

# Where browsers (encoding.spec.whatwg.org) differ from the codecs.
BROWSERS = {
    ("koi8-u", b"\xae"): "\u045e", ("koi8-u", b"\xbe"): "\u040e",
    ("gb18030", b"\x80"): "\u20ac", ("gb18030", b"\xa3\xa0"): "\u3000",
}


def character(name, codecs, data):
    if (name, data) in BROWSERS:
        return BROWSERS[name, data]
    for codec in codecs.split():
        try:
            text = data.decode(codec)
        except UnicodeDecodeError:
            continue
        if len(text) == 1 and ord(text) not in PRIVATE and (name in SINGLE or ord(text) >= 0xA0):
            return text
    # Browsers read the unused bytes of single-byte encodings below 0xA0 as control characters.
    return chr(data[0]) if name in SINGLE and data[0] < 0xA0 else NONE


lines = []
for name, codecs in {**SINGLE, **DOUBLE}.items():
    codes = [bytes([b]) for b in range(0x80, 0x100)]
    if name in DOUBLE:
        codes += [bytes([first, second]) for first in range(0x81, 0xFF) for second in range(0x40, 0xFF)]
    lines.append(name + "\t" + "".join(character(name, codecs, code) for code in codes))
pathlib.Path(__file__).with_name("tables.gz").write_bytes(gzip.compress("\n".join(lines).encode(), mtime=0))
