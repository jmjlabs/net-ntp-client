(function () {
  const badge = document.getElementById("wasmStatus");
  const term = document.getElementById("terminalOut");
  const refBadge = document.getElementById("refBadge");
  const profileEl = document.getElementById("profile");
  const skewEl = document.getElementById("localSkew");
  const fwdEl = document.getElementById("fwdDelay");
  const revEl = document.getElementById("revDelay");
  const samplesEl = document.getElementById("samples");

  const presets = {
    sync: { profile: "stratum-quorum", skew: -84.5, fwd: 12, rev: 12, samples: "4" },
    asym: { profile: "stratum-quorum", skew: -84.5, fwd: 37, rev: 12, samples: "4" },
    kod: { profile: "kod-rate", skew: -20, fwd: 10, rev: 10, samples: "2" },
    spoof: { profile: "spoof-org", skew: -20, fwd: 10, rev: 10, samples: "2" }
  };

  document.querySelectorAll("[data-preset]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const p = presets[btn.dataset.preset];
      if (!p) return;
      profileEl.value = p.profile;
      skewEl.value = String(p.skew);
      fwdEl.value = String(p.fwd);
      revEl.value = String(p.rev);
      samplesEl.value = p.samples;
      runSync();
    });
  });

  function runSync() {
    if (typeof window.jmjDemoDispatch !== "function") return;
    const res = JSON.parse(window.jmjDemoDispatch(JSON.stringify({
      profile: profileEl.value,
      local_skew_ms: parseFloat(skewEl.value || "0"),
      forward_delay_ms: parseFloat(fwdEl.value || "12"),
      reverse_delay_ms: parseFloat(revEl.value || "12"),
      samples_per_host: parseInt(samplesEl.value || "4", 10)
    })));

    term.textContent = res.trace_log;
    if (res.error || !res.quorum) {
      refBadge.textContent = "Rejected";
      document.getElementById("mOffset").textContent = "ERR";
      document.getElementById("mRTT").textContent = "—";
      document.getElementById("mJitter").textContent = "—";
      document.getElementById("mStratum").textContent = "KoD / Guard";
      return;
    }

    const q = res.quorum;
    refBadge.textContent = q.best.server;
    document.getElementById("mOffset").textContent = (q.best.offset_ms >= 0 ? "+" : "") + q.best.offset_ms.toFixed(2) + " ms";
    document.getElementById("mRTT").textContent = q.best.rtt_ms.toFixed(2) + " ms";
    document.getElementById("mJitter").textContent = q.jitter_ms.toFixed(3) + " ms";
    document.getElementById("mStratum").textContent = "S" + q.best.stratum + " (" + q.best.reference + ")";
  }

  document.getElementById("syncBtn").addEventListener("click", runSync);

  async function bootWasm() {
    try {
      const go = new Go();
      const result = await WebAssembly.instantiateStreaming(fetch("./demo.wasm"), go.importObject);
      go.run(result.instance);
      badge.textContent = "Go 1.27 WASM Active";
      badge.classList.add("ready");
      runSync();
    } catch (err) {
      badge.textContent = "WASM Load Failed";
      term.textContent = "Unable to load demo.wasm: " + err.message;
    }
  }

  bootWasm();
})();
