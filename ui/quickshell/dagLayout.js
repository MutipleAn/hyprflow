.pragma library

// Layered DAG layout engine: handles fan-out, fan-in, and bounded on_reject cycles cleanly.
function computeLayout(tasks, edges, canvasWidth) {
    var workers = [];
    var byId = {};
    for (var i = 0; i < (tasks ? tasks.length : 0); i++) {
        var t = tasks[i];
        if (t.kind === "master") continue; // Master Agent lives in HeaderBar pill, not DAG body
        workers.push(t);
        byId[t.id] = t;
    }

    if (workers.length === 0) {
        return { nodes: [], edges: [], width: Math.max(canvasWidth || 640, 480), height: 320 };
    }

    // Separate forward edges from explicit cycle back-edges (on_reject)
    var fwdAdj = {};
    var inDeg = {};
    for (var w = 0; w < workers.length; w++) {
        fwdAdj[workers[w].id] = [];
        inDeg[workers[w].id] = 0;
    }

    var safeEdges = edges || [];
    for (var e = 0; e < safeEdges.length; e++) {
        var ed = safeEdges[e];
        if (!byId[ed.from_task_id] || !byId[ed.to_task_id]) continue;
        if (ed.condition === "on_reject") continue;
        fwdAdj[ed.from_task_id].push(ed.to_task_id);
        inDeg[ed.to_task_id] = (inDeg[ed.to_task_id] || 0) + 1;
    }

    // Topological layering (longest-path depth from roots; cycle-safe via visit cap)
    var depth = {};
    var queue = [];
    for (var k = 0; k < workers.length; k++) {
        var id = workers[k].id;
        if (inDeg[id] === 0) {
            depth[id] = 0;
            queue.push(id);
        }
    }
    // Fallback if all nodes had incoming edges
    if (queue.length === 0) {
        depth[workers[0].id] = 0;
        queue.push(workers[0].id);
    }

    var maxSteps = workers.length * workers.length + 10;
    var steps = 0;
    while (queue.length > 0 && steps < maxSteps) {
        steps++;
        var cur = queue.shift();
        var nexts = fwdAdj[cur] || [];
        for (var j = 0; j < nexts.length; j++) {
            var nxt = nexts[j];
            var cand = (depth[cur] || 0) + 1;
            if (depth[nxt] === undefined || (cand > depth[nxt] && cand < workers.length)) {
                depth[nxt] = cand;
                queue.push(nxt);
            }
        }
    }

    // Group nodes by layer
    var layers = {};
    var maxLayer = 0;
    for (var m = 0; m < workers.length; m++) {
        var tk = workers[m];
        var lyr = depth[tk.id] !== undefined ? depth[tk.id] : 0;
        if (lyr > maxLayer) maxLayer = lyr;
        if (!layers[lyr]) layers[lyr] = [];
        layers[lyr].push(tk);
    }

    var cardW = 248;
    var cardH = 88;
    var gapX = 28;
    var gapY = 56;
    var padX = 44;
    var padY = 28;

    // Determine required canvas width
    var maxCols = 1;
    for (var l = 0; l <= maxLayer; l++) {
        if (layers[l] && layers[l].length > maxCols) {
            maxCols = layers[l].length;
        }
    }
    var contentW = maxCols * cardW + Math.max(0, maxCols - 1) * gapX + padX * 2;
    var totalW = Math.max(canvasWidth || 620, contentW);

    var positioned = [];
    var posById = {};

    for (var row = 0; row <= maxLayer; row++) {
        var items = layers[row] || [];
        if (items.length === 0) continue;
        var rowW = items.length * cardW + (items.length - 1) * gapX;
        var startX = Math.round((totalW - rowW) / 2);
        var y = padY + row * (cardH + gapY);

        for (var col = 0; col < items.length; col++) {
            var node = {
                task: items[col],
                id: items[col].id,
                row: row,
                col: col,
                x: startX + col * (cardW + gapX),
                y: y,
                w: cardW,
                h: cardH
            };
            positioned.push(node);
            posById[node.id] = node;
        }
    }

    var laidEdges = [];
    for (var ei = 0; ei < safeEdges.length; ei++) {
        var edge = safeEdges[ei];
        var src = posById[edge.from_task_id];
        var dst = posById[edge.to_task_id];
        if (!src || !dst) continue;
        var isBack = edge.condition === "on_reject" || dst.row <= src.row;
        laidEdges.push({
            id: edge.id,
            from: src,
            to: dst,
            condition: edge.condition || "on_pass",
            maxLoops: edge.max_loops || 0,
            loopCount: edge.loop_count || 0,
            isBack: isBack
        });
    }

    var totalH = Math.max(320, padY * 2 + (maxLayer + 1) * cardH + maxLayer * gapY + 20);
    return {
        nodes: positioned,
        edges: laidEdges,
        width: totalW,
        height: totalH
    };
}

// Vim-style directional navigation (j=down, k=up, h=left, l=right) across laid-out nodes.
function moveSelection(nodes, currentId, dir) {
    if (!nodes || nodes.length === 0) return "";
    var cur = null;
    for (var i = 0; i < nodes.length; i++) {
        if (nodes[i].id === currentId) {
            cur = nodes[i];
            break;
        }
    }
    if (!cur) return nodes[0].id;

    var best = null;
    var bestScore = 1e12;
    var cx = cur.x + cur.w / 2;
    var cy = cur.y + cur.h / 2;

    for (var j = 0; j < nodes.length; j++) {
        var cand = nodes[j];
        if (cand.id === cur.id) continue;
        var nx = cand.x + cand.w / 2;
        var ny = cand.y + cand.h / 2;
        var dx = nx - cx;
        var dy = ny - cy;

        if (dir === "down" && cand.row > cur.row) {
            var s1 = (cand.row - cur.row) * 1000 + Math.abs(dx);
            if (s1 < bestScore) { bestScore = s1; best = cand; }
        } else if (dir === "up" && cand.row < cur.row) {
            var s2 = (cur.row - cand.row) * 1000 + Math.abs(dx);
            if (s2 < bestScore) { bestScore = s2; best = cand; }
        } else if (dir === "right" && cand.row === cur.row && dx > 0) {
            if (dx < bestScore) { bestScore = dx; best = cand; }
        } else if (dir === "left" && cand.row === cur.row && dx < 0) {
            if (-dx < bestScore) { bestScore = -dx; best = cand; }
        }
    }

    // Wrap fallback for j/k linear traversal
    if (!best && (dir === "down" || dir === "up")) {
        var idx = -1;
        for (var k = 0; k < nodes.length; k++) {
            if (nodes[k].id === cur.id) { idx = k; break; }
        }
        if (idx >= 0) {
            var nextIdx = dir === "down" ? (idx + 1) % nodes.length : (idx - 1 + nodes.length) % nodes.length;
            return nodes[nextIdx].id;
        }
    }
    return best ? best.id : cur.id;
}
