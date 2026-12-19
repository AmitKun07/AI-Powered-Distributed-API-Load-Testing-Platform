import { BrowserRouter, Routes, Route } from "react-router-dom";
import { SessionProvider } from "./contexts/SessionContext";
import Dashboard from "./pages/Dashboard";
import LoadTestPage from "./pages/LoadTest";
import BulkTestsPage from "./pages/BulkTests";
import BulkTestDetailPage from "./pages/BulkTestDetail";
import ResultsPage from "./pages/Results";
import TestDetailPage from "./pages/TestDetail";
import Requests from "./pages/Request";
import Settings from "./pages/Setting";
import NotFound from "./pages/NotFound";

export default function App() {
  return (
    <SessionProvider>
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<Dashboard />} />
          <Route path="/load-test" element={<LoadTestPage />} />
          <Route path="/bulk-tests" element={<BulkTestsPage />} />
          <Route path="/bulk-tests/:id" element={<BulkTestDetailPage />} />
          <Route path="/results" element={<ResultsPage />} />
          <Route path="/tests/:id" element={<TestDetailPage />} />
          <Route path="/requests" element={<Requests />} />
          <Route path="/settings" element={<Settings />} />
          <Route path="*" element={<NotFound />} />
        </Routes>
      </BrowserRouter>
    </SessionProvider>
  );
}
