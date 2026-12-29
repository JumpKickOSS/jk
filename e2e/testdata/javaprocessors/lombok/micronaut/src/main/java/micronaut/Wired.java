package micronaut;

import jakarta.inject.Singleton;

@Singleton
@lombok.RequiredArgsConstructor
public class Wired {
    private final Extra extra;
}
