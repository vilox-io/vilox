import {useWorkspace} from './workspace';
import {OverviewPage} from './pages/overview';
import {DevicesPage} from './pages/devices';
import {PlanPage} from './pages/plan';
import {RunPage} from './pages/run';
import {ExplorePage} from './pages/explore';
import {InspectorPage} from './pages/inspector';
import {CapturePage} from './pages/capture';
import {ReportsPage} from './pages/reports';
import {SettingsPage} from './pages/settings';
export function StudioRouter() {
  const {route, projectSelection} = useWorkspace();
  const Page = {
    overview: OverviewPage,
    devices: DevicesPage,
    plan: PlanPage,
    run: RunPage,
    explore: ExplorePage,
    inspect: InspectorPage,
    traffic: CapturePage,
    reports: ReportsPage,
    settings: SettingsPage
  }[route.tab];
  return <Page key={projectSelection} />;
}
