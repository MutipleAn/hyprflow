.pragma library

// Subtree-aware layered DAG layout engine:
// - Splits independent connected components so disconnected stages never collide on row 0
// - Assigns each fan-out branch its own persistent horizontal subtree column (unequal depths stay aligned)
// - Reserves per-column right-side corridors for on_reject back-edges and staggers nested loops
function computeLayout(tasks, edges, canvasWidth) {
    var workers = [];
    var byId = {};
    var origIdx = {};
    for (var i = 0; i < (tasks ? tasks.length : 0); i++) {
        var t = tasks[i];
        if (t.kind === "master") continue; // Master Agent lives in HeaderBar pill, not DAG body
        origIdx[t.id] = workers.length;
        workers.push(t);
        byId[t.id] = t;
    }

    if (workers.length === 0) {
        return { nodes: [], edges: [], width: Math.max(canvasWidth || 640, 480), height: 320 };
    }

    var safeEdges = [];
    for (var ei = 0; ei < (edges ? edges.length : 0); ei++) {
        var e = edges[ei];
        if (byId[e.from_task_id] && byId[e.to_task_id]) {
            safeEdges.push(e);
        }
    }

    var cardW = 240;
    var cardH = 84;
    var gapX = 24;
    var gapY = 48;
    var padX = 36;
    var padY = 28;
    var baseLoopPad = 72;
    var compGapX = 48;
    var compGapY = 56;

    // 1. Partition into undirected connected components
    var undir = {};
    for (var w = 0; w < workers.length; w++) undir[workers[w].id] = [];
    for (var ue = 0; ue < safeEdges.length; ue++) {
        var ued = safeEdges[ue];
        undir[ued.from_task_id].push(ued.to_task_id);
        undir[ued.to_task_id].push(ued.from_task_id);
    }

    var visited = {};
    var components = [];
    for (var ci = 0; ci < workers.length; ci++) {
        var startId = workers[ci].id;
        if (visited[startId]) continue;
        var compNodes = [];
        var compSet = {};
        var bfs = [startId];
        visited[startId] = true;
        while (bfs.length > 0) {
            var cur = bfs.shift();
            compNodes.push(byId[cur]);
            compSet[cur] = true;
            var nbs = undir[cur] || [];
            for (var ni = 0; ni < nbs.length; ni++) {
                if (!visited[nbs[ni]]) {
                    visited[nbs[ni]] = true;
                    bfs.push(nbs[ni]);
                }
            }
        }
        var compEdges = [];
        for (var ce = 0; ce < safeEdges.length; ce++) {
            if (compSet[safeEdges[ce].from_task_id] && compSet[safeEdges[ce].to_task_id]) {
                compEdges.push(safeEdges[ce]);
            }
        }
        var minCreated = 1e18;
        var minOrig = 1e9;
        for (var k = 0; k < compNodes.length; k++) {
            var ct = compNodes[k].created_at || 0;
            if (ct > 0 && ct < minCreated) minCreated = ct;
            if (origIdx[compNodes[k].id] < minOrig) minOrig = origIdx[compNodes[k].id];
        }
        components.push({
            nodes: compNodes,
            edges: compEdges,
            minCreated: minCreated,
            minOrig: minOrig
        });
    }

    components.sort(function(a, b) {
        if (a.minCreated !== b.minCreated) return a.minCreated - b.minCreated;
        return a.minOrig - b.minOrig;
    });

    function layoutComponent(comp) {
        var nodes = comp.nodes;
        var cEdges = comp.edges;
        var fwdOut = {};
        var fwdIn = {};
        var backEdges = [];
        for (var i = 0; i < nodes.length; i++) {
            fwdOut[nodes[i].id] = [];
            fwdIn[nodes[i].id] = [];
        }
        for (var e = 0; e < cEdges.length; e++) {
            var ed = cEdges[e];
            if (ed.condition === "on_reject" || ed.condition === "on_fix") {
                backEdges.push(ed);
                continue;
            }
            fwdOut[ed.from_task_id].push(ed.to_task_id);
            fwdIn[ed.to_task_id].push(ed.from_task_id);
        }

        // Identify side-branch reject handlers (nodes entered ONLY via on_reject, e.g. 3d Debug Agent)
        var rejectSideSource = {};
        for (var rs = 0; rs < backEdges.length; rs++) {
            var rbed = backEdges[rs];
            if (rbed.condition === "on_reject" && fwdIn[rbed.to_task_id].length === 0 && !rejectSideSource[rbed.to_task_id]) {
                rejectSideSource[rbed.to_task_id] = rbed.from_task_id;
            }
        }

        // Longest-path topological depth from true forward roots
        var depth = {};
        var queue = [];
        for (var r = 0; r < nodes.length; r++) {
            var nid = nodes[r].id;
            if (fwdIn[nid].length === 0 && !rejectSideSource[nid]) {
                depth[nid] = 0;
                queue.push(nid);
            }
        }
        if (queue.length === 0) {
            depth[nodes[0].id] = 0;
            queue.push(nodes[0].id);
        }

        var maxSteps = nodes.length * nodes.length + 10;
        var steps = 0;
        while (queue.length > 0 && steps < maxSteps) {
            steps++;
            var cur = queue.shift();
            var nexts = fwdOut[cur] || [];
            for (var j = 0; j < nexts.length; j++) {
                var nxt = nexts[j];
                var cand = (depth[cur] || 0) + 1;
                if (depth[nxt] === undefined || (cand > depth[nxt] && cand < nodes.length)) {
                    depth[nxt] = cand;
                    queue.push(nxt);
                }
            }
        }

        // Place reject-handler side nodes on the same row as their on_reject source, then propagate any forward children
        var sideQueue = [];
        for (var rSide = 0; rSide < nodes.length; rSide++) {
            var sid = nodes[rSide].id;
            if (rejectSideSource[sid]) {
                var srcId = rejectSideSource[sid];
                depth[sid] = depth[srcId] !== undefined ? depth[srcId] : 0;
                sideQueue.push(sid);
            }
        }
        var sSteps = 0;
        while (sideQueue.length > 0 && sSteps < maxSteps) {
            sSteps++;
            var sCur = sideQueue.shift();
            var sNexts = fwdOut[sCur] || [];
            for (var sj = 0; sj < sNexts.length; sj++) {
                var sNxt = sNexts[sj];
                var sCand = (depth[sCur] || 0) + 1;
                if (depth[sNxt] === undefined || (sCand > depth[sNxt] && sCand < nodes.length)) {
                    depth[sNxt] = sCand;
                    sideQueue.push(sNxt);
                }
            }
        }

        // Group into layers
        var layers = {};
        var maxRow = 0;
        for (var m = 0; m < nodes.length; m++) {
            var tk = nodes[m];
            var lyr = depth[tk.id] !== undefined ? depth[tk.id] : 0;
            depth[tk.id] = lyr;
            if (lyr > maxRow) maxRow = lyr;
            if (!layers[lyr]) layers[lyr] = [];
            layers[lyr].push(tk);
        }

        function nodeOrderTie(a, b) {
            var ca = a.created_at || 0;
            var cb = b.created_at || 0;
            if (ca !== cb) return ca - cb;
            return origIdx[a.id] - origIdx[b.id];
        }

        // Initial layer ordering + barycenter sweeps
        for (var row = 0; row <= maxRow; row++) {
            if (layers[row]) layers[row].sort(nodeOrderTie);
        }
        var layerPos = {};
        function refreshLayerPos() {
            for (var rr = 0; rr <= maxRow; rr++) {
                var arr = layers[rr] || [];
                for (var idx = 0; idx < arr.length; idx++) layerPos[arr[idx].id] = idx;
            }
        }
        refreshLayerPos();

        // Top-down barycenter by parents
        for (var r1 = 1; r1 <= maxRow; r1++) {
            var arr1 = layers[r1] || [];
            arr1.sort(function(a, b) {
                var pa = fwdIn[a.id] || [];
                var pb = fwdIn[b.id] || [];
                var ba = pa.length > 0 ? avgPos(pa, layerPos) : layerPos[a.id];
                var bb = pb.length > 0 ? avgPos(pb, layerPos) : layerPos[b.id];
                if (Math.abs(ba - bb) > 1e-6) return ba - bb;
                return nodeOrderTie(a, b);
            });
            refreshLayerPos();
        }
        // Bottom-up barycenter by children (aligns multi-root parents above merge node)
        for (var r2 = maxRow - 1; r2 >= 0; r2--) {
            var arr2 = layers[r2] || [];
            arr2.sort(function(a, b) {
                var ca = fwdOut[a.id] || [];
                var cb = fwdOut[b.id] || [];
                if (ca.length > 0 && cb.length > 0) {
                    var ba = avgPos(ca, layerPos);
                    var bb = avgPos(cb, layerPos);
                    if (Math.abs(ba - bb) > 1e-6) return ba - bb;
                }
                return nodeOrderTie(a, b);
            });
            refreshLayerPos();
        }

        // Identify right-side loop corridor needs per node
        var loopHits = {};
        for (var bi = 0; bi < backEdges.length; bi++) {
            var bed = backEdges[bi];
            var u = bed.from_task_id;
            var v = bed.to_task_id;
            // Side-branch edges (3 --on_reject--> 3d, 3d --on_fix--> 2) use the dedicated side gap, not right U-turn corridor
            if (rejectSideSource[v] === u || rejectSideSource[u]) continue;
            // Diamond left-child back-edge (e.g. 3a -> 2 when 2 fans out to [3a, 3b]):
            // routes on the LEFT side, so it does not need right-side corridor
            var dstKids = fwdOut[v] || [];
            var isLeftFanBack = (dstKids.length > 1 && dstKids.indexOf(u) === 0);
            if (isLeftFanBack) continue;

            loopHits[u] = (loopHits[u] || 0) + 1;
            loopHits[v] = (loopHits[v] || 0) + 1;
            // Walk up single-parent chain from u toward v to reserve corridor for intermediate nodes
            var curWalk = u;
            var guard = 0;
            while (curWalk && curWalk !== v && guard < nodes.length) {
                guard++;
                var ps = fwdIn[curWalk] || [];
                if (ps.length !== 1) break;
                curWalk = ps[0];
                if (curWalk !== v) {
                    loopHits[curWalk] = (loopHits[curWalk] || 0) + 1;
                }
            }
        }
        var rightPad = {};
        for (var ri = 0; ri < nodes.length; ri++) {
            var id = nodes[ri].id;
            var hits = loopHits[id] || 0;
            rightPad[id] = hits > 0 ? (baseLoopPad + Math.max(0, hits - 1) * 20) : 0;
        }

        // Build tree ownership: single-parent children belong to their parent's subtree;
        // 0-parent roots and multi-parent merge nodes act as tree roots.
        var treeParent = {};
        var treeChildren = {};
        var treeRoots = [];
        for (var ti = 0; ti < nodes.length; ti++) {
            treeChildren[nodes[ti].id] = [];
        }
        for (var tj = 0; tj < nodes.length; tj++) {
            var tid = nodes[tj].id;
            var ins = fwdIn[tid] || [];
            if (ins.length === 1) {
                treeParent[tid] = ins[0];
                treeChildren[ins[0]].push(tid);
            } else {
                treeParent[tid] = null;
                treeRoots.push(tid);
            }
        }
        for (var tk2 = 0; tk2 < nodes.length; tk2++) {
            var pid = nodes[tk2].id;
            treeChildren[pid].sort(function(a, b) {
                if (depth[a] !== depth[b]) return depth[a] - depth[b];
                return (layerPos[a] || 0) - (layerPos[b] || 0);
            });
        }

        // Bottom-up subtree footprint width
        var subW = {};
        function computeSubW(u) {
            if (subW[u] !== undefined) return subW[u];
            var ownW = cardW + rightPad[u];
            var kids = treeChildren[u] || [];
            if (kids.length === 0) {
                subW[u] = ownW;
                return ownW;
            }
            var total = 0;
            for (var i = 0; i < kids.length; i++) {
                if (i > 0) total += gapX;
                total += computeSubW(kids[i]);
            }
            subW[u] = Math.max(ownW, total);
            return subW[u];
        }
        for (var tr = 0; tr < treeRoots.length; tr++) {
            computeSubW(treeRoots[tr]);
        }

        // Place a tree starting at leftX and record nodeX + member list
        var nodeX = {};
        var treeMembers = {};
        function placeSubtree(u, leftX, rootTag) {
            treeMembers[rootTag].push(u);
            var kids = treeChildren[u] || [];
            if (kids.length === 0) {
                nodeX[u] = Math.round(leftX);
                return nodeX[u] + cardW / 2;
            }
            var kidsTotalW = 0;
            for (var i = 0; i < kids.length; i++) {
                if (i > 0) kidsTotalW += gapX;
                kidsTotalW += subW[kids[i]];
            }
            var ownW = cardW + rightPad[u];
            var cx = leftX + Math.max(0, (ownW - kidsTotalW) / 2);
            var firstCenter = 0;
            var lastCenter = 0;
            for (var j = 0; j < kids.length; j++) {
                var cCenter = placeSubtree(kids[j], cx, rootTag);
                if (j === 0) firstCenter = cCenter;
                lastCenter = cCenter;
                cx += subW[kids[j]] + gapX;
            }
            var center = (firstCenter + lastCenter) / 2;
            nodeX[u] = Math.round(center - cardW / 2);
            return nodeX[u] + cardW / 2;
        }

        function shiftSubtree(u, dx) {
            nodeX[u] += dx;
            var kids = treeChildren[u] || [];
            for (var i = 0; i < kids.length; i++) shiftSubtree(kids[i], dx);
        }

        // Sort tree roots: place primary roots & merge roots first, then reject-handler side branches
        treeRoots.sort(function(a, b) {
            var sa = rejectSideSource[a] ? 1 : 0;
            var sb = rejectSideSource[b] ? 1 : 0;
            if (sa !== sb) return sa - sb;
            if (depth[a] !== depth[b]) return depth[a] - depth[b];
            return (layerPos[a] || 0) - (layerPos[b] || 0);
        });

        var cursorX = 0;
        for (var trIdx = 0; trIdx < treeRoots.length; trIdx++) {
            var rootId = treeRoots[trIdx];
            treeMembers[rootId] = [];
            if (rejectSideSource[rootId]) {
                var srcN = rejectSideSource[rootId];
                var baseX = nodeX[srcN] !== undefined ? nodeX[srcN] : cursorX;
                var sideX = baseX + cardW + Math.max(gapX + 48, baseLoopPad);
                placeSubtree(rootId, sideX, rootId);
                continue;
            }
            var parents = fwdIn[rootId] || [];
            if (parents.length === 0) {
                placeSubtree(rootId, cursorX, rootId);
                cursorX += subW[rootId] + gapX;
            } else {
                // Merge root: center directly under the average card center of its placed parents
                var sumP = 0;
                var cntP = 0;
                for (var pi = 0; pi < parents.length; pi++) {
                    if (nodeX[parents[pi]] !== undefined) {
                        sumP += nodeX[parents[pi]] + cardW / 2;
                        cntP++;
                    }
                }
                var relCenter = placeSubtree(rootId, 0, rootId);
                if (cntP > 0) {
                    var targetCenter = sumP / cntP;
                    var dx = Math.round(targetCenter - relCenter);
                    var members = treeMembers[rootId];
                    for (var mi = 0; mi < members.length; mi++) nodeX[members[mi]] += dx;
                }
            }
        }

        // Per-row overlap resolution (preserves subtree columns while preventing collisions)
        for (var pass = 0; pass < 2; pass++) {
            for (var rChk = 0; rChk <= maxRow; rChk++) {
                var rowNodes = (layers[rChk] || []).slice();
                rowNodes.sort(function(a, b) {
                    if (nodeX[a.id] !== nodeX[b.id]) return nodeX[a.id] - nodeX[b.id];
                    return (layerPos[a.id] || 0) - (layerPos[b.id] || 0);
                });
                for (var k2 = 1; k2 < rowNodes.length; k2++) {
                    var prev = rowNodes[k2 - 1];
                    var curN = rowNodes[k2];
                    var minCurX = nodeX[prev.id] + cardW + rightPad[prev.id] + gapX;
                    if (nodeX[curN.id] < minCurX) {
                        var push = minCurX - nodeX[curN.id];
                        shiftSubtree(curN.id, push);
                    }
                }
            }
        }

        // Re-center pure parent nodes above their single/multi children after any push
        for (var rUp = maxRow - 1; rUp >= 0; rUp--) {
            var upNodes = layers[rUp] || [];
            for (var ui = 0; ui < upNodes.length; ui++) {
                var uId = upNodes[ui].id;
                var kidsUp = treeChildren[uId] || [];
                if (kidsUp.length > 0) {
                    var minC = 1e12;
                    var maxC = -1e12;
                    for (var ki = 0; ki < kidsUp.length; ki++) {
                        var cc = nodeX[kidsUp[ki]] + cardW / 2;
                        if (cc < minC) minC = cc;
                        if (cc > maxC) maxC = cc;
                    }
                    var idealX = Math.round((minC + maxC) / 2 - cardW / 2);
                    // Only snap if it doesn't collide with row neighbors
                    var canSnap = true;
                    for (var oi = 0; oi < upNodes.length; oi++) {
                        var otherId = upNodes[oi].id;
                        if (otherId === uId) continue;
                        var oLeft = nodeX[otherId];
                        var oRight = nodeX[otherId] + cardW + rightPad[otherId];
                        var nLeft = idealX;
                        var nRight = idealX + cardW + rightPad[uId];
                        if (nLeft < oRight + gapX && oLeft < nRight + gapX) {
                            canSnap = false;
                            break;
                        }
                    }
                    if (canSnap) nodeX[uId] = idealX;
                }
            }
        }

        // Check if any left-side diamond back-edge or right-blocked vertical back-edge needs extra left margin
        var extraLeft = 0;
        for (var lb = 0; lb < backEdges.length; lb++) {
            var lbed = backEdges[lb];
            var uL = lbed.from_task_id;
            var vL = lbed.to_task_id;
            if (rejectSideSource[vL] === uL || rejectSideSource[uL]) continue;
            if (nodeX[uL] + cardW / 2 < nodeX[vL] - 10) {
                extraLeft = Math.max(extraLeft, baseLoopPad);
                continue;
            }
            // Check if a side card sits to the right of this vertical back-edge (e.g. 3d beside 3 blocks 4 -> 2)
            var maxR = Math.max(nodeX[uL] + cardW, nodeX[vL] + cardW);
            var minRowB = Math.min(depth[uL], depth[vL]);
            var maxRowB = Math.max(depth[uL], depth[vL]);
            for (var chk = 0; chk < nodes.length; chk++) {
                var cnd = nodes[chk];
                if (cnd.id === uL || cnd.id === vL) continue;
                if (depth[cnd.id] >= minRowB && depth[cnd.id] <= maxRowB &&
                    nodeX[cnd.id] < maxR + baseLoopPad + 80 && nodeX[cnd.id] + cardW > maxR + 4) {
                    extraLeft = Math.max(extraLeft, baseLoopPad);
                    break;
                }
            }
        }

        // Normalize coordinates to [extraLeft, ...]
        var minX = 1e12;
        var maxRight = -1e12;
        for (var ni2 = 0; ni2 < nodes.length; ni2++) {
            var nid2 = nodes[ni2].id;
            if (nodeX[nid2] < minX) minX = nodeX[nid2];
        }
        for (var ni3 = 0; ni3 < nodes.length; ni3++) {
            var nid3 = nodes[ni3].id;
            nodeX[nid3] = nodeX[nid3] - minX + extraLeft;
            var rEdge = nodeX[nid3] + cardW + rightPad[nid3];
            if (rEdge > maxRight) maxRight = rEdge;
        }

        var placedNodes = [];
        for (var rowOut = 0; rowOut <= maxRow; rowOut++) {
            var rowArr = (layers[rowOut] || []).slice();
            rowArr.sort(function(a, b) { return nodeX[a.id] - nodeX[b.id]; });
            for (var colOut = 0; colOut < rowArr.length; colOut++) {
                var tkOut = rowArr[colOut];
                placedNodes.push({
                    task: tkOut,
                    id: tkOut.id,
                    row: rowOut,
                    col: colOut,
                    x: nodeX[tkOut.id],
                    y: rowOut * (cardH + gapY),
                    w: cardW,
                    h: cardH,
                    rightPad: rightPad[tkOut.id]
                });
            }
        }

        return {
            nodes: placedNodes,
            width: Math.max(cardW, maxRight),
            height: (maxRow + 1) * cardH + maxRow * gapY
        };
    }

    function avgPos(idList, posMap) {
        var sum = 0;
        for (var i = 0; i < idList.length; i++) sum += (posMap[idList[i]] || 0);
        return sum / idList.length;
    }

    // 2. Layout each component and arrange components into balanced horizontal bands
    var compLayouts = [];
    for (var c = 0; c < components.length; c++) {
        compLayouts.push(layoutComponent(components[c]));
    }

    var maxBandW = Math.max(canvasWidth || 760, 1120);
    var bands = [];
    var curBand = { comps: [], width: 0, height: 0 };
    for (var cl = 0; cl < compLayouts.length; cl++) {
        var layout = compLayouts[cl];
        var nextW = curBand.comps.length === 0 ? layout.width : (curBand.width + compGapX + layout.width);
        if (curBand.comps.length > 0 && nextW > maxBandW) {
            bands.push(curBand);
            curBand = { comps: [layout], width: layout.width, height: layout.height };
        } else {
            curBand.comps.push(layout);
            curBand.width = nextW;
            if (layout.height > curBand.height) curBand.height = layout.height;
        }
    }
    if (curBand.comps.length > 0) bands.push(curBand);

    var maxContentW = 0;
    var totalContentH = 0;
    for (var b = 0; b < bands.length; b++) {
        if (bands[b].width > maxContentW) maxContentW = bands[b].width;
        if (b > 0) totalContentH += compGapY;
        totalContentH += bands[b].height;
    }

    var totalW = Math.max(canvasWidth || 620, maxContentW + padX * 2);
    var totalH = Math.max(320, totalContentH + padY * 2 + 12);

    var positioned = [];
    var posById = {};
    var curY = padY;
    var globalRowOffset = 0;

    for (var bi2 = 0; bi2 < bands.length; bi2++) {
        var band = bands[bi2];
        var startX = Math.round((totalW - band.width) / 2);
        var curX = startX;
        var bandMaxRow = 0;

        for (var bj = 0; bj < band.comps.length; bj++) {
            var compL = band.comps[bj];
            for (var nIdx = 0; nIdx < compL.nodes.length; nIdx++) {
                var nd = compL.nodes[nIdx];
                if (nd.row > bandMaxRow) bandMaxRow = nd.row;
                var placed = {
                    task: nd.task,
                    id: nd.id,
                    row: nd.row + globalRowOffset,
                    col: nd.col,
                    x: curX + nd.x,
                    y: curY + nd.y,
                    w: nd.w,
                    h: nd.h,
                    rightPad: nd.rightPad
                };
                positioned.push(placed);
                posById[placed.id] = placed;
            }
            curX += compL.width + compGapX;
        }
        curY += band.height + compGapY;
        globalRowOffset += bandMaxRow + 1;
    }

    // 3. Build laid edges with back-edge style, side & non-overlapping lane assignment
    var laidEdges = [];
    var backList = [];
    for (var ei2 = 0; ei2 < safeEdges.length; ei2++) {
        var edge = safeEdges[ei2];
        var src = posById[edge.from_task_id];
        var dst = posById[edge.to_task_id];
        if (!src || !dst) continue;
        var isBack = edge.condition === "on_reject" || edge.condition === "on_fix" || dst.row <= src.row;
        var style = "forward";
        var side = "right";
        if (isBack) {
            if (edge.condition === "on_reject" && dst.row === src.row && dst.x > src.x + src.w / 2) {
                style = "horiz_right";
            } else if (edge.condition === "on_fix" && src.x > dst.x + dst.w / 2 && src.row >= dst.row) {
                style = "fix_up_left";
            } else {
                style = "arc";
                if (src.x + src.w / 2 < dst.x - 10) {
                    side = "left";
                } else {
                    // Auto-flip to left if any card/side-branch occupies the right side between src and dst
                    var maxR2 = Math.max(src.x + src.w, dst.x + dst.w);
                    var yLo = Math.min(src.y, dst.y);
                    var yHi = Math.max(src.y + src.h, dst.y + dst.h);
                    for (var pn = 0; pn < positioned.length; pn++) {
                        var other = positioned[pn];
                        if (other.id === src.id || other.id === dst.id) continue;
                        if (other.y < yHi && other.y + other.h > yLo &&
                            other.x < maxR2 + baseLoopPad + 80 && other.x + other.w > maxR2 + 4) {
                            side = "left";
                            break;
                        }
                    }
                }
            }
        }
        var laid = {
            id: edge.id,
            from: src,
            to: dst,
            condition: edge.condition || "on_pass",
            maxLoops: edge.max_loops || 0,
            loopCount: edge.loop_count || 0,
            isBack: isBack,
            style: style,
            side: side,
            lane: 0
        };
        laidEdges.push(laid);
        if (isBack && style === "arc") backList.push(laid);
    }

    // Stagger overlapping back-edges on the same side & column
    for (var bl1 = 0; bl1 < backList.length; bl1++) {
        var e1 = backList[bl1];
        var y1Min = Math.min(e1.from.y, e1.to.y);
        var y1Max = Math.max(e1.from.y + e1.from.h, e1.to.y + e1.to.h);
        var x1Anchor = e1.side === "left" ? Math.min(e1.from.x, e1.to.x) : Math.max(e1.from.x + e1.from.w, e1.to.x + e1.to.w);
        var usedLanes = {};
        for (var bl2 = 0; bl2 < bl1; bl2++) {
            var e2 = backList[bl2];
            if (e2.side !== e1.side) continue;
            var x2Anchor = e2.side === "left" ? Math.min(e2.from.x, e2.to.x) : Math.max(e2.from.x + e2.from.w, e2.to.x + e2.to.w);
            if (Math.abs(x1Anchor - x2Anchor) > 80) continue;
            var y2Min = Math.min(e2.from.y, e2.to.y);
            var y2Max = Math.max(e2.from.y + e2.from.h, e2.to.y + e2.to.h);
            if (y1Min < y2Max && y2Min < y1Max) {
                usedLanes[e2.lane] = true;
            }
        }
        var lane = 0;
        while (usedLanes[lane]) lane++;
        e1.lane = lane;
    }

    return {
        nodes: positioned,
        edges: laidEdges,
        width: totalW,
        height: totalH
    };
}

// Pick the highest-priority active task for initial focus (gate -> running -> failed -> pending -> latest).
function pickDefaultTaskId(nodes) {
    if (!nodes || nodes.length === 0) return "";
    var priority = function(st) {
        if (st === "gate_pending" || st === "waiting_input") return 0;
        if (st === "running") return 1;
        if (st === "failed") return 2;
        if (st === "pending") return 3;
        return 4;
    };
    var best = nodes[0];
    var bestP = priority(best.task ? best.task.status : "");
    for (var i = 1; i < nodes.length; i++) {
        var nd = nodes[i];
        var p = priority(nd.task ? nd.task.status : "");
        if (p < bestP) {
            best = nd;
            bestP = p;
        } else if (p === bestP && p === 4) {
            // All done: focus the latest/deepest node rather than the oldest root
            if (nd.row > best.row || (nd.row === best.row && nd.x > best.x)) {
                best = nd;
            }
        }
    }
    return best.id;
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
            var s1 = (cand.row - cur.row) * 1000 + Math.abs(dx) * 1.5;
            if (s1 < bestScore) { bestScore = s1; best = cand; }
        } else if (dir === "up" && cand.row < cur.row) {
            var s2 = (cur.row - cand.row) * 1000 + Math.abs(dx) * 1.5;
            if (s2 < bestScore) { bestScore = s2; best = cand; }
        } else if (dir === "right" && cand.row === cur.row && dx > 0) {
            if (dx < bestScore) { bestScore = dx; best = cand; }
        } else if (dir === "left" && cand.row === cur.row && dx < 0) {
            if (-dx < bestScore) { bestScore = -dx; best = cand; }
        }
    }

    // Fallback for left/right across unequal-depth subtrees (e.g. from row 5 to neighboring subtree's row 4)
    if (!best && (dir === "left" || dir === "right")) {
        for (var h = 0; h < nodes.length; h++) {
            var c2 = nodes[h];
            if (c2.id === cur.id) continue;
            var dx2 = (c2.x + c2.w / 2) - cx;
            var dy2 = (c2.y + c2.h / 2) - cy;
            if (dir === "right" && dx2 > cur.w * 0.4) {
                var sr = Math.abs(dy2) * 2.5 + dx2;
                if (sr < bestScore) { bestScore = sr; best = c2; }
            } else if (dir === "left" && dx2 < -cur.w * 0.4) {
                var sl = Math.abs(dy2) * 2.5 - dx2;
                if (sl < bestScore) { bestScore = sl; best = c2; }
            }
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
