import React from 'react';
import {createRoot} from 'react-dom/client';
import {StudioShell} from './studio-shell';
import {WorkspaceProvider} from './studio/workspace';
import {StudioRouter} from './studio/router';
import './styles.css';

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <WorkspaceProvider>
      <StudioShell>
        <StudioRouter />
      </StudioShell>
    </WorkspaceProvider>
  </React.StrictMode>
);
