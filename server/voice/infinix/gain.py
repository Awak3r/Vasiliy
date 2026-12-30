import numpy as np

def pcm(wave):
    x = wave * 1.4
    delta = np.maximum(np.abs(x) - 0.7, 0.0)
    y = np.where(delta > 0, np.sign(x) * (0.7 + 0.15 * delta / (0.15 + delta)), x)
    return (y * 32767).astype('<i2').tobytes()
