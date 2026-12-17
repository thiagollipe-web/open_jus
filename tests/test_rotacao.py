import httpx
import pytest

from openjus.config import Settings
from openjus.datajud import DataJudClient, DataJudError


async def test_rotacao_e_sigilo(tmp_path):
    arquivo = tmp_path / "key"
    numero = "00000011120258260001"
    source = {"numeroProcesso": numero, "nivelSigilo": 1, "classe": {"nome": "restrito"}}

    def responder(request):
        assert request.headers["Authorization"] == "APIKey " + arquivo.read_text()
        return httpx.Response(200, json={"hits": {"hits": [{"_source": source}]}})

    async with httpx.AsyncClient(transport=httpx.MockTransport(responder)) as client:
        api = DataJudClient(Settings(datajud_api_key_file=arquivo), client)
        for key in ("teste1", "teste2"):
            arquivo.write_text(key)
            p = await api.consultar(numero)
            assert p.nivel_sigilo > 0 and p.classe is None
        del source["nivelSigilo"]
        with pytest.raises(DataJudError):
            await api.consultar(numero)
