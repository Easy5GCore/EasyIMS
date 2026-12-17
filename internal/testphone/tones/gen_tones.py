# Generates the test phone's tone as AMR-WB (all 9 modes) and AMR (all 8
# modes) storage-format files (RFC 4867 section 5), and checks each by
# decoding it back. Libraries: libvo-amrwbenc (encode WB), libopencore-amrwb
# (decode WB), libopencore-amrnb (encode and decode NB), the Apache-2.0
# libraries Ubuntu ships (the same ones the PSTN gateway's codec_amr uses).
#
# The tone: one second, looped; a 1 kHz beep from 0.10 s to 0.50 s at
# -12 dBFS with 10 ms fades, silence otherwise. Each mode is encoded three
# times in a row and the third loop kept, so the encoder state at the loop's
# start is the one of continuous playback.
#
# Run (the files are committed; this is only needed to change the tone):
#   apt-get download libvo-amrwbenc0 libopencore-amrwb0   # into an empty dir
#   dpkg-deb -x <each .deb> <dir>
#   python3 -I gen_tones.py <dir>/usr/lib/x86_64-linux-gnu/libvo-amrwbenc.so.0 \
#     <dir>/usr/lib/x86_64-linux-gnu/libopencore-amrwb.so.0 \
#     /usr/lib/x86_64-linux-gnu/libopencore-amrnb.so.0 internal/testphone/tones
# It prints, for each mode, the beep's level at 1 kHz against the pause after
# decoding (all above 90 dB when generated).
import ctypes, math, os, sys

WBENC, WBDEC, NB, OUT = sys.argv[1:5]
wbenc = ctypes.CDLL(WBENC); wbdec = ctypes.CDLL(WBDEC); nb = ctypes.CDLL(NB)
P = ctypes.c_void_p
SP = ctypes.POINTER(ctypes.c_short)
UB = ctypes.POINTER(ctypes.c_ubyte)
for f, r, a in [
    (wbenc.E_IF_init, P, []),
    (wbenc.E_IF_encode, ctypes.c_int, [P, ctypes.c_int, SP, UB, ctypes.c_int]),
    (wbenc.E_IF_exit, None, [P]),
    (wbdec.D_IF_init, P, []),
    (wbdec.D_IF_decode, None, [P, UB, SP, ctypes.c_int]),
    (wbdec.D_IF_exit, None, [P]),
    (nb.Encoder_Interface_init, P, [ctypes.c_int]),
    (nb.Encoder_Interface_Encode, ctypes.c_int, [P, ctypes.c_int, SP, UB, ctypes.c_int]),
    (nb.Encoder_Interface_exit, None, [P]),
    (nb.Decoder_Interface_init, P, []),
    (nb.Decoder_Interface_Decode, None, [P, UB, SP, ctypes.c_int]),
    (nb.Decoder_Interface_exit, None, [P]),
]:
    f.restype = r
    f.argtypes = a

FREQ, AMP = 1000.0, 0.25 * 32767
ON0, ON1 = 0.10, 0.50  # the beep, seconds into each 1 s loop
FADE = 0.01


def pattern(rate):
    out = []
    for i in range(rate):  # one second
        t = i / rate
        v = 0.0
        if ON0 <= t < ON1:
            g = min(1.0, (t - ON0) / FADE, (ON1 - t) / FADE)
            v = AMP * g * math.sin(2 * math.pi * FREQ * t)
        out.append(int(round(v)))
    return out


def goertzel(x, rate, f):
    k = 2 * math.cos(2 * math.pi * f / rate)
    s1 = s2 = 0.0
    for v in x:
        s0 = v + k * s1 - s2
        s2, s1 = s1, s0
    return s1 * s1 + s2 * s2 - k * s1 * s2


def run(kind, rate, modes, magic, ext):
    pcm = pattern(rate)
    fl = rate // 50
    for mode in modes:
        st = wbenc.E_IF_init() if kind == "wb" else nb.Encoder_Interface_init(0)
        frames = []
        buf = (ctypes.c_ubyte * 64)()
        # Three loops; the last is kept, so the encoder's state at its start
        # is the one of continuous playback.
        for loop in range(3):
            for i in range(50):
                sp = (ctypes.c_short * fl)(*pcm[i * fl:(i + 1) * fl])
                if kind == "wb":
                    n = wbenc.E_IF_encode(st, mode, sp, buf, 0)
                else:
                    n = nb.Encoder_Interface_Encode(st, mode, sp, buf, 0)
                if loop == 2:
                    frames.append(bytes(buf[:n]))
        (wbenc.E_IF_exit if kind == "wb" else nb.Encoder_Interface_exit)(st)
        fts = {(f[0] >> 3) & 15 for f in frames}
        assert fts == {mode}, (kind, mode, fts)
        data = magic + b"".join(frames)
        with open(os.path.join(OUT, "tone_%s_m%d.%s" % (kind, mode, ext)), "wb") as fh:
            fh.write(data)
        # Decode three loops back to back, as a phone hears them, and compare
        # the beep with the pause in the last one.
        ds = wbdec.D_IF_init() if kind == "wb" else nb.Decoder_Interface_init()
        out = []
        for loop in range(3):
            for f in frames:
                inb = (ctypes.c_ubyte * len(f))(*f)
                sy = (ctypes.c_short * fl)()
                if kind == "wb":
                    wbdec.D_IF_decode(ds, inb, sy, 0)
                else:
                    nb.Decoder_Interface_Decode(ds, inb, sy, 0)
                if loop == 2:
                    out.extend(sy)
        on = out[int(0.2 * rate):int(0.45 * rate)]
        off = out[int(0.6 * rate):int(0.95 * rate)]
        pon = goertzel(on, rate, FREQ) / len(on)
        poff = goertzel(off, rate, FREQ) / len(off) + 1e-9
        rms = math.sqrt(sum(v * v for v in on) / len(on))
        print("%s mode %d: %d frames, %d bytes, beep/pause at 1 kHz %.1f dB, beep rms %.0f (sent %.0f)"
              % (kind, mode, len(frames), len(data), 10 * math.log10(pon / poff), rms, AMP / math.sqrt(2)))


run("wb", 16000, range(9), b"#!AMR-WB\n", "awb")
run("nb", 8000, range(8), b"#!AMR\n", "amr")
