---
type: fixed
bump: patch
---

With more than eight sessions open, terminals on screen now get fast GPU drawing before hidden ones. Before, the first eight sessions kept it even while hidden, so newer ones drew slowly and used far more CPU. Up to eight terminals can have it at once, so a bigger grid still draws the rest the slower way.
