import { render } from '@solidjs/web';
import { hashHistory } from '@solidjs/router';
import { createApp } from './App';
import './styles.css';

const root = document.getElementById('root');
if (!root) throw new Error('index.html has no #root');

const App = createApp(hashHistory());
render(() => <App />, root);
