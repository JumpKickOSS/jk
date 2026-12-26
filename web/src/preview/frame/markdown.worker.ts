import { marked } from 'marked';
import { answerTasks } from './work';

// Markdown, as GitHub reads it, to HTML that nobody has cleaned yet (document.ts does).
answerTasks((text) => marked.parse(text, { gfm: true, async: false }));
