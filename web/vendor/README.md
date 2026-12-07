# Vendored UI libraries

Copied from the npm registry tarballs (integrity checked against the registry's sha512).
No CDN and no npm at runtime: these files are embedded in the binary.

| Library | Version | License | Files |
| --- | --- | --- | --- |
| [uPlot](https://github.com/leeoniya/uPlot) | 1.6.32 | MIT | `uplot/uPlot.iife.min.js`, `uplot/uPlot.min.css` |
| [Tabulator](https://tabulator.info) | 6.7.1 | MIT | `tabulator/tabulator.min.js`, `tabulator/tabulator.min.css`, `tabulator/tabulator_midnight.min.css` |

To update: download `https://registry.npmjs.org/<pkg>/-/<pkg>-<version>.tgz`, check its
integrity, copy the same files from `package/dist/` and the `LICENSE`, and update this table.
