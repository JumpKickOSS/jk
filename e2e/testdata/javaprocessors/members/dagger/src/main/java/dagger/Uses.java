package dagger;

public class Uses {
    Object made() {
        return DaggerMain_App.create().main();
    }
}
