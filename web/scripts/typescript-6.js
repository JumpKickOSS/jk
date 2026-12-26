// typescript-eslint reads TypeScript through the JavaScript API of 6.0, which TypeScript 7 no longer
// has, and takes the package named `typescript`. Its requires get typescript-6 (an npm alias of
// TypeScript 6.0) instead; everything else sees TypeScript 7. Imported before typescript-eslint.
import { registerHooks } from 'node:module';

registerHooks({
  resolve: (specifier, context, next) =>
    next(specifier.replace(/^typescript(?=$|\/)/, 'typescript-6'), context),
});
