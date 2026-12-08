const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { test } = require("node:test");
const { runInNewContext } = require("node:vm");

test("exam retakes wait for the final audio and use a fresh buffer", async () => {
    const template = readFileSync(join(__dirname, "exam.templ"), "utf8");
    const script = [...template.matchAll(/<script>([\s\S]*?)<\/script>/g)]
        .map((match) => match[1]).find((script) => script.includes('querySelectorAll("[data-audio-recorder]")'));
    const elements = new Map();
    const recorders = [];
    const playbackBlobs = [];
    let releasedTracks = 0;

    function getElement(name) {
        if (!elements.has(name)) {
            elements.set(name, {
                classList: { add() {}, remove() {}, toggle() {} },
                addEventListener(event, handler) { this[event] = handler; },
                removeAttribute() {},
                load() {},
                pause() {},
            });
        }
        return elements.get(name);
    }

    const box = {
        getAttribute: (name) => name === "data-audio-recorder" ? "question" : "180",
        querySelector: (selector) => getElement(selector.split('"')[0].slice(1, -1)),
    };

    class Recorder {
        constructor() { recorders.push(this); }
        start() { this.state = "recording"; }
        stop() { this.state = "inactive"; }
        finish(text) {
            this.ondataavailable({ data: new Blob([text], { type: "audio/ogg;codecs=opus" }) });
            this.onstop();
        }
    }

    runInNewContext(script, {
        window: { isSecureContext: true, MediaRecorder: Recorder, addEventListener() {}, setInterval() {} },
        document: {
            getElementById: () => null,
            querySelectorAll: (selector) => selector === "[data-audio-recorder]" ? [box] : [],
            addEventListener() {},
        },
        navigator: { mediaDevices: {
            getUserMedia: async () => ({ getTracks: () => [{ stop() { releasedTracks++; } }] }),
        } },
        MediaRecorder: Recorder,
        Blob,
        performance,
        setInterval: () => 1,
        clearInterval() {},
        URL: {
            createObjectURL(blob) {
                playbackBlobs.push(blob);
                return "blob:take-" + playbackBlobs.length;
            },
            revokeObjectURL() {},
        },
    });

    const start = getElement("data-audio-start");
    const stop = getElement("data-audio-stop");
    const status = getElement("data-audio-status");
    await start.click();
    stop.click();
    assert.equal(status.textContent, "Finalizing…");
    assert.equal(start.disabled, true);
    assert.equal(releasedTracks, 0);
    await start.click();
    assert.equal(recorders.length, 1);
    recorders[0].finish("first take");
    assert.equal(status.textContent, "Recorded");
    assert.equal(releasedTracks, 1);

    await start.click();
    stop.click();
    recorders[1].finish("second take");
    assert.equal(await playbackBlobs[0].text(), "first take");
    assert.equal(await playbackBlobs[1].text(), "second take");
    assert.equal(playbackBlobs[1].type, "audio/ogg;codecs=opus");
    assert.equal(releasedTracks, 2);
});
