"""Reproduce the complete-pair table and registered pressure analysis."""
from pathlib import Path

import numpy as np
import pandas as pd
from scipy.stats import binomtest


def pressure_seconds(times: np.ndarray, psi: np.ndarray, end: float) -> float:
    assert times[0] == 0 and times[-1] >= end and np.all(np.diff(times) >= 0)
    return float(np.diff(times.clip(max=end)) @ (psi[:-1] >= 10))


def sign_p(differences: np.ndarray) -> float | None:
    n = np.count_nonzero(differences)
    return binomtest(sum(differences > 0), n, alternative="greater").pvalue if n else None


def main() -> None:
    rows = []
    for f in sorted(Path(__file__).with_name("records").glob("*/agents.json")):
        agents = pd.read_json(f).set_index("agent").sort_index()
        assert list(agents.index) == [1, 2, 3, 4] and (agents.seconds > 0).all()
        samples = pd.read_csv(f.with_name("samples.csv"))
        assert samples.notna().all().all() and samples.current_bytes.max() <= 6144 * 2**20
        assert (samples.oom_kill.diff().dropna() >= 0).all()
        seconds = pressure_seconds(samples.seconds.to_numpy(), samples.some_avg10.to_numpy(),
                                   agents.seconds.max())
        pair, arm, *_ = f.parent.name.split("-")
        rows.append(dict(pair=int(pair), arm=arm, pressure=seconds, times=agents.seconds,
            exits=agents.exit, answers=agents.answer, kills=int(samples.oom_kill.iat[-1]-samples.oom_kill.iat[0]),
            room=6144-samples.current_bytes.max()/2**20, host=samples.host_avail_mib.min()))
    table = pd.DataFrame(rows)
    ordered = table.set_index(["pair", "arm"], verify_integrity=True)
    assert len(table) == 20
    pressure = table.pivot(index="pair", columns="arm", values="pressure")
    assert pressure.shape == (10, 2) and pressure.notna().all().all()
    answers = pd.DataFrame(ordered.answers.tolist(), index=ordered.index)
    success = pd.DataFrame(ordered.exits.tolist(), index=ordered.index).eq(0)
    assert answers.where(success).nunique().eq(1).all()
    mean_seconds = ordered.times.map(np.mean).unstack()
    slower = mean_seconds.K-mean_seconds.F
    print(f"Per-pair mean verdict time K minus F: median {slower.median():.3f} s; "
          f"K faster in {(slower<0).sum()} of {len(slower)} pairs.")
    for row in rows:
        times = " / ".join(row["times"].map("{:.2f}".format))
        exits = " / ".join(row["exits"].astype(str))
        print(f"| {row['pair']} | {row['arm']} | {row['pressure']:.2f} | {times} | {exits} | "
              f"{row['kills']} | {row['room']:.0f} | {row['host']:.0f} |")
    diff = (pressure.F-pressure.K).to_numpy()
    boot = np.random.default_rng(42).choice(diff, size=(1000,len(diff)))
    ci = np.quantile(np.median(boot, axis=1), [.025,.975])
    trimmed = np.sort(diff)[2:-2]
    print(f"n={len(diff)}, wins={sum(diff>0)}, ties={sum(diff==0)}, losses={sum(diff<0)}, "
          f"p={sign_p(diff)}, median={np.median(diff):.3f} s, bootstrap CI={ci.round(3)} s, "
          f"trimmed median={np.median(trimmed):.3f} s, trimmed p={sign_p(trimmed)}.")
    print("Successful workers:", success.sum().sum(), "of", success.size)
    print("Distinct verified answers by seed:", answers.where(success).max().to_list())
    print("Scoped OOM kills by arm:", table.groupby("arm").kills.sum().to_dict())


if __name__ == "__main__":
    main()
