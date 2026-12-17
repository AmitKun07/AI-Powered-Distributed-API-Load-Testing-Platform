import { BrowserRouter, Routes, Route } from "react-router-dom";
import Dashboard from "./pages/Dashboard";
import LoadTestPage from "./pages/LoadTest";
import ResultsPage from "./pages/Results";
import TestDetailPage from "./pages/TestDetail";
import Requests from "./pages/Request";
import Settings from "./pages/Setting";
import NotFound from "./pages/NotFound";

export default function App() {
  return (
    <BrowserRouter>
      <Routes>
        <Route path="/" element={<Dashboard />} />
        <Route path="/load-test" element={<LoadTestPage />} />
        <Route path="/results" element={<ResultsPage />} />
        <Route path="/tests/:id" element={<TestDetailPage />} />
        <Route path="/requests" element={<Requests />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="*" element={<NotFound />} />
      </Routes>
    </BrowserRouter>
  );
}
