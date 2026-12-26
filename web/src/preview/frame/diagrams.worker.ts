import mermaid from 'mermaid';
import { answerTasks } from './work';

// A diagram's text to an SVG document, which the frame shows as a picture. Mermaid 13 needs no DOM,
// so a diagram it never finishes holds up this worker alone.
mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'dark', suppressErrorRendering: true });
let drawn = 0;
answerTasks(async (text) => (await mermaid.render(`diagram-${++drawn}`, text)).svg);
